package catalog

// ResetLocal drops all loaded local entries between tests.
func ResetLocal() { _ = setLocal(nil) }
