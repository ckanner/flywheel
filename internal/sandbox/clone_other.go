//go:build !darwin

package sandbox

// CopyFlags copies directories; other platforms have no clonefile flag.
const CopyFlags = "-Rp"
