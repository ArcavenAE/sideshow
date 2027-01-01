package release

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	refMain = "@refs/heads/main"

	signedTarball = "demo-1.0.0-arcaven.tar.gz.bundle"
	signedAttest  = "demo-1.0.0-arcaven.tar.gz.attest.v2.bundle"
)

// sanCosign returns the real cosign Verifier pointed at a stand-in binary. The
// stand-in reads the certificate identity recorded beside each bundle (in
// <bundle>.san) and applies the --certificate-identity-regexp it is given, so
// the identities here are made up and everything else is the production path.
func sanCosign(t *testing.T) Verifier {
	t.Helper()
	script := filepath.Join(t.TempDir(), "cosign")
	body := `#!/bin/sh
re=""; bundle=""
while [ $# -gt 0 ]; do
	case "$1" in
	--certificate-identity-regexp) re="$2"; shift ;;
	--bundle) bundle="$2"; shift ;;
	esac
	shift
done
grep -E -q -e "$re" "$bundle.san" && exit 0
echo "none of the expected identities matched"
exit 1
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	v, err := NewCosign(script)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func verifySigned(t *testing.T, tarballSAN, attestSAN string) (*Result, error) {
	t.Helper()
	fx := buildRelease(t, buildOpts{v2Schema: "0.2.0"})
	for name, san := range map[string]string{signedTarball: tarballSAN, signedAttest: attestSAN} {
		if err := os.WriteFile(filepath.Join(fx.dir, name+".san"), []byte(san+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return Verify(fx.dir, "demo", sanCosign(t), Options{})
}

var packTags = []string{"bmad-v6.12.4-r3", "vsdd-factory-v1.0.0-rc.25", "wardrobe-v0.1.0"}

func TestVerify_TagSignedTarballWithTheReattestAttestationInstalls(t *testing.T) {
	for _, tag := range packTags {
		t.Run(tag, func(t *testing.T) {
			res, err := verifySigned(t, sanBuild+"@refs/tags/"+tag, sanReattest+refMain)
			if err != nil || res == nil {
				t.Fatalf("Verify = %v, %v; want the release accepted", res, err)
			}
		})
	}
}

func TestVerify_TagSignedTarballWithAnyOtherAttestationIsRefused(t *testing.T) {
	for _, tag := range packTags {
		ref := "@refs/tags/" + tag
		for _, a := range []struct{ name, san string }{
			{"build-pack on main", sanBuild + refMain},
			{"release-pack on main", sanRelease + refMain},
			{"build-pack at the tag", sanBuild + ref},
			{"release-pack at the tag", sanRelease + ref},
			{"reattest at the tag", sanReattest + ref},
		} {
			t.Run(tag+"/"+a.name, func(t *testing.T) {
				res, err := verifySigned(t, sanBuild+ref, a.san)
				if err == nil || res != nil {
					t.Fatalf("Verify accepted a tarball signed at %s with an attestation from %s", tag, a.san)
				}
				if !strings.Contains(err.Error(), "check for demo-1.0.0-arcaven.tar.gz") {
					t.Fatalf("Verify = %v; want an identity refusal", err)
				}
			})
		}
	}
}

func TestVerify_MainSignedTarballInstalls(t *testing.T) {
	for _, c := range []struct{ name, tarball, attest string }{
		{"build-pack", sanBuild, sanBuild},
		{"release-pack", sanRelease, sanRelease},
		{"build-pack with reattest", sanBuild, sanReattest},
	} {
		t.Run(c.name, func(t *testing.T) {
			res, err := verifySigned(t, c.tarball+refMain, c.attest+refMain)
			if err != nil || res == nil {
				t.Fatalf("Verify = %v, %v; want the release accepted", res, err)
			}
		})
	}
}

// Tarball identities that no attestation can carry in.
func TestVerify_OtherTarballIdentitiesStayRefused(t *testing.T) {
	for _, c := range []struct{ name, san string }{
		{"release-pack at a tag", sanRelease + "@refs/tags/bmad-v6.12.4-r3"},
		{"reattest on main", sanReattest + refMain},
		{"build-pack at a non-version tag", sanBuild + "@refs/tags/latest"},
		{"build-pack on another branch", sanBuild + "@refs/heads/feature"},
		{"a fork at a tag", sanForkOwner + "@refs/tags/bmad-v6.12.4-r3"},
	} {
		t.Run(c.name, func(t *testing.T) {
			res, err := verifySigned(t, c.san, sanReattest+refMain)
			if err == nil || res != nil {
				t.Fatalf("Verify accepted a tarball signed by %s", c.san)
			}
		})
	}
}
