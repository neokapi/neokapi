// Package sqlitetest gives each test a SQLite content store of its own,
// copied from one migrated once per test binary.
//
// Migrating the content store from nothing runs every migration in its own
// transaction. Under the race detector the pure-Go SQLite driver makes that
// about two seconds a store, which a package with dozens of SQLite-backed
// tests pays dozens of times. Copying a migrated file costs milliseconds, and
// the store the test opens on the copy still runs its own Migrate, which finds
// the schema current and checks the ledger.
package sqlitetest

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/neokapi/neokapi/bowrain/store/sqlitestore"
)

var (
	templateOnce sync.Once
	templateDir  string
	templatePath string
	templateErr  error
)

// NewStore opens a content store on a copy of the migrated template, in a
// file named name under the test's temporary directory, and closes it when
// the test ends.
func NewStore(t testing.TB, name string) *sqlitestore.SQLiteStore {
	t.Helper()
	cs, err := sqlitestore.NewSQLiteStore(Path(t, name))
	if err != nil {
		t.Fatalf("open the content store copied from the template: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// Path copies the migrated template to a file named name under the test's
// temporary directory and returns its path, for a test that opens the content
// store itself.
func Path(t testing.TB, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	CopyTemplate(t, path)
	return path
}

// CopyTemplate writes a migrated content store database to path.
func CopyTemplate(t testing.TB, path string) {
	t.Helper()
	tmpl, err := template()
	if err != nil {
		t.Fatalf("build the content store template: %v", err)
	}
	if err := copyFile(tmpl, path); err != nil {
		t.Fatalf("copy the content store template: %v", err)
	}
}

// template migrates a content store once per test binary and returns the
// path of its database file. The store is closed before the path is handed
// out: closing the last connection checkpoints the write-ahead log into the
// file, so the file alone holds the whole schema.
func template() (string, error) {
	templateOnce.Do(func() {
		dir, err := os.MkdirTemp("", "bowrain-sqlitetest-")
		if err != nil {
			templateErr = err
			return
		}
		templateDir = dir
		templatePath, templateErr = build(filepath.Join(dir, "template.db"))
	})
	return templatePath, templateErr
}

func build(path string) (string, error) {
	cs, err := sqlitestore.NewSQLiteStore(path)
	if err != nil {
		return "", err
	}
	if err := cs.Close(); err != nil {
		return "", err
	}
	for _, side := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(path + side); err == nil {
			return "", fmt.Errorf("the template left %s behind after it closed", filepath.Base(path+side))
		}
	}
	return path, nil
}

// Cleanup removes the template's directory, whether or not the build
// succeeded. A package's TestMain calls it after the tests have run.
func Cleanup() {
	if templateDir != "" {
		_ = os.RemoveAll(templateDir)
	}
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
