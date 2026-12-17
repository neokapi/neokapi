package workspace

import "github.com/neokapi/neokapi/core/storage"

// RegistryForTest returns the workspace's registry database.
func RegistryForTest(w *Workspace) *storage.DB { return w.registry }
