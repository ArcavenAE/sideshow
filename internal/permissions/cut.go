package permissions

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"

	"github.com/ArcavenAE/sideshow/internal/atomicfile"
)

// AllowRules returns the rules in every permissions.allow list in the settings
// file at path, a repeated key included, which are the lists CutAllowRules
// visits. A missing file has none.
func AllowRules(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read settings: %w", err)
	}
	// The walk stops at the end of the first value, so check the whole file.
	var doc any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse settings: %w", err)
	}
	lists, err := allowLists(data)
	if err != nil {
		return nil, fmt.Errorf("parse settings: %w", err)
	}
	var rules []string
	for _, list := range lists {
		for _, e := range list {
			var rule string
			if json.Unmarshal(data[e.start:e.end], &rule) == nil {
				rules = append(rules, rule)
			}
		}
	}
	return rules, nil
}

// CutAllowRules removes rules from every permissions.allow list in the
// settings file at path. Each rule goes with its comma and the space beside it,
// and every other byte stays. Parsing and writing the whole file again would drop duplicate keys and round large
// numbers. A file with no write permission is refused, and so is anything but a
// regular file: the caller passes the path with its links resolved.
func CutAllowRules(path string, rules []string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("check settings: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("it is not a regular file")
	}
	if info.Mode().Perm()&0o200 == 0 {
		return fmt.Errorf("it is read-only")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read settings: %w", err)
	}
	out, err := cutRules(data, rules)
	if err != nil {
		return fmt.Errorf("parse settings: %w", err)
	}
	return atomicfile.WriteFile(path, out, 0o644)
}

// span is one value's place in a document.
type span struct{ start, end int }

// allowLists returns the places of the values in each permissions.allow list.
func allowLists(data []byte) ([][]span, error) {
	var lists [][]span
	dec := json.NewDecoder(bytes.NewReader(data))
	err := eachMember(dec, func(key string) error {
		if key != "permissions" {
			return skipValue(dec)
		}
		return eachMember(dec, func(key string) error {
			if key != "allow" {
				return skipValue(dec)
			}
			list, err := elements(dec)
			lists = append(lists, list)
			return err
		})
	})
	return lists, err
}

func cutRules(data []byte, rules []string) ([]byte, error) {
	lists, err := allowLists(data)
	if err != nil {
		return nil, err
	}
	// Last list first, so that the earlier places stay true.
	for _, list := range slices.Backward(lists) {
		data = cutFromList(data, list, rules)
	}
	return data, nil
}

// cutFromList rewrites the inside of one list without the rules. A kept value
// keeps the separator that stood before it.
func cutFromList(data []byte, list []span, rules []string) []byte {
	var inside []byte
	kept, cut := 0, false
	for i, e := range list {
		var rule string
		if json.Unmarshal(data[e.start:e.end], &rule) == nil && slices.Contains(rules, rule) {
			cut = true
			continue
		}
		if kept > 0 {
			inside = append(inside, data[list[i-1].end:e.start]...)
		}
		inside = append(inside, data[e.start:e.end]...)
		kept++
	}
	if !cut {
		return data
	}
	start, end := list[0].start, list[len(list)-1].end
	if kept == 0 {
		// Nothing is left, so the space around the values goes too.
		start = bytes.LastIndexByte(data[:start], '[') + 1
		end += bytes.IndexByte(data[end:], ']')
	}
	return slices.Concat(data[:start], inside, data[end:])
}

// eachMember calls fn for each key of the object that starts at the next
// token; fn consumes the value. A value that is no object is passed over.
func eachMember(dec *json.Decoder, fn func(key string) error) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if tok != json.Delim('{') {
		return skipRest(dec, tok)
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return err
		}
		name, _ := key.(string)
		if err := fn(name); err != nil {
			return err
		}
	}
	_, err = dec.Token()
	return err
}

// elements returns the places of the values in the list that starts at the
// next token.
func elements(dec *json.Decoder) ([]span, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if tok != json.Delim('[') {
		return nil, skipRest(dec, tok)
	}
	var list []span
	for dec.More() {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, err
		}
		end := int(dec.InputOffset())
		list = append(list, span{end - len(raw), end})
	}
	_, err = dec.Token()
	return list, err
}

func skipValue(dec *json.Decoder) error {
	var raw json.RawMessage
	return dec.Decode(&raw)
}

// skipRest consumes what is left of the value that tok opened.
func skipRest(dec *json.Decoder, tok json.Token) error {
	if tok != json.Delim('[') && tok != json.Delim('{') {
		return nil
	}
	for depth := 1; depth > 0; {
		t, err := dec.Token()
		if err != nil {
			return err
		}
		switch t {
		case json.Delim('['), json.Delim('{'):
			depth++
		case json.Delim(']'), json.Delim('}'):
			depth--
		}
	}
	return nil
}
