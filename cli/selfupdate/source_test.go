package selfupdate

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDetect_EnvOverrideWins(t *testing.T) {
	t.Setenv("KAPI_INSTALL_SOURCE", "Homebrew")
	if got := Detect(); got != SourceHomebrew {
		t.Fatalf("Detect() = %q, want %q (env override, case-insensitive)", got, SourceHomebrew)
	}
}

func TestSourceFromPath(t *testing.T) {
	cases := []struct {
		path string
		want Source
	}{
		{"/opt/homebrew/Cellar/kapi-cli/1.1.0/bin/kapi", SourceHomebrew},
		{"/home/linuxbrew/.linuxbrew/bin/kapi", SourceHomebrew},
		{`C:\Users\me\AppData\Local\Microsoft\WinGet\Packages\Neokapi.KapiCli\kapi.exe`, SourceWinget},
		{`C:\Users\me\scoop\apps\kapi\current\kapi.exe`, SourceScoop},
		{"/usr/bin/kapi", SourceUnknown}, // sourceFromPackage looks for the package
		{"/home/me/.local/bin/kapi", SourceUnknown},
	}
	for _, tc := range cases {
		if got := sourceFromPath(tc.path); got != tc.want {
			t.Errorf("sourceFromPath(%q) = %q, want %q", tc.path, got, tc.want)
		}
	}
}

func TestSourceFromPackage(t *testing.T) {
	const list = "/.\n/usr\n/usr/bin\n/usr/bin/kapi\n/usr/share/doc/kapi-cli/LICENSE\n"
	license := map[string]string{packagedLicense: "Apache License"}
	cases := []struct {
		name  string
		exe   string
		files map[string]string
		want  Source
	}{
		{"deb", packagedKapi, map[string]string{dpkgFileList: list, packagedLicense: "Apache License"}, SourceDeb},
		{"deb without documentation", packagedKapi, map[string]string{dpkgFileList: list}, SourceDeb},
		{"rpm", packagedKapi, license, SourceRPM},
		{"archive in /usr/bin", packagedKapi, nil, SourceUnknown},
		{"archive in /usr/local/bin beside a deb", "usr/local/bin/kapi", map[string]string{dpkgFileList: list}, SourceUnknown},
		{"archive in /usr/local/bin beside an rpm", "usr/local/bin/kapi", license, SourceUnknown},
		{"another program of a package named kapi-cli", packagedKapi, map[string]string{dpkgFileList: "/usr/bin/kapi-old\n"}, SourceUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for name, content := range tc.files {
				path := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if got := sourceFromPackage(root, filepath.Join(root, tc.exe)); got != tc.want {
				t.Errorf("sourceFromPackage(%q) = %q, want %q", tc.exe, got, tc.want)
			}
		})
	}
}

func TestManaged(t *testing.T) {
	managed := []Source{SourceHomebrew, SourceWinget, SourceScoop, SourceDeb, SourceRPM}
	for _, s := range managed {
		if !s.Managed() {
			t.Errorf("%q.Managed() = false, want true", s)
		}
	}
	for _, s := range []Source{SourceTarball, SourceUnknown} {
		if s.Managed() {
			t.Errorf("%q.Managed() = true, want false", s)
		}
	}
}

func TestCanSelfReplace(t *testing.T) {
	// Managed installs never self-replace, regardless of writability.
	if CanSelfReplace(SourceHomebrew) {
		t.Error("CanSelfReplace(homebrew) = true, want false")
	}
}

// Root can write to /usr/bin, so the path itself keeps an update from replacing a
// program that a package may own.
func TestMaybePackaged(t *testing.T) {
	packaged := filepath.Join("/", packagedKapi)
	for _, tc := range []struct {
		source Source
		exe    string
		want   bool
	}{
		{SourceUnknown, packaged, true},
		{SourceUnknown, "/usr/local/bin/kapi", false},
		{SourceTarball, packaged, false},
	} {
		if got := maybePackaged(tc.source, tc.exe); got != tc.want {
			t.Errorf("maybePackaged(%q, %q) = %v, want %v", tc.source, tc.exe, got, tc.want)
		}
	}
}

func TestDirWritable(t *testing.T) {
	dir := t.TempDir()
	if !dirWritable(dir) {
		t.Errorf("dirWritable(%q) = false, want true", dir)
	}
	missing := filepath.Join(dir, "does-not-exist")
	if dirWritable(missing) {
		t.Errorf("dirWritable(%q) = true, want false (missing dir)", missing)
	}
}

func TestBinaryName(t *testing.T) {
	// Sanity: a non-empty name that ends in kapi[.exe].
	n := binaryName()
	if n != "kapi" && n != "kapi.exe" {
		t.Fatalf("binaryName() = %q", n)
	}
}

func TestExecutablePath(t *testing.T) {
	p, err := ExecutablePath()
	if err != nil {
		t.Fatalf("ExecutablePath() error: %v", err)
	}
	if !filepath.IsAbs(p) {
		t.Errorf("ExecutablePath() = %q, want absolute", p)
	}
	if _, err := os.Stat(p); err != nil {
		t.Errorf("ExecutablePath() %q does not exist: %v", p, err)
	}
}
