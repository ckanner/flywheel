package e2e

import "os"

// Also used by the source-only checks on hosts without the macOS lab.
func host() string {
	if h := os.Getenv("FW_E2E_HOST"); h != "" {
		return h
	}
	return "rex"
}

func read(path string) string { b, _ := os.ReadFile(path); return string(b) }
