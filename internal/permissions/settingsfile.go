package permissions

// SettingsFile is a settings file opened for reading and cutting rules.
type SettingsFile struct{ path string }

// OpenSettings opens the settings file at path, which has its links resolved.
func OpenSettings(path string) (*SettingsFile, error) {
	return &SettingsFile{path: path}, nil
}

// CutAllowRules removes rules as the function of the same name does.
func (f *SettingsFile) CutAllowRules(rules []string) error {
	return CutAllowRules(f.path, rules)
}

// Close releases the file.
func (f *SettingsFile) Close() error { return nil }
