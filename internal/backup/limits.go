package backup

// Size limits shared by backup creation and restore, so a created backup can always be restored.
const (
	// MaxDatabaseBytes caps gateway.db. The append-only audit log makes it grow without bound.
	MaxDatabaseBytes = 64 << 30
	// MaxFileBytes caps every other file (certificates, configuration).
	MaxFileBytes = 128 << 20
	// MaxArchiveBytes caps the whole unpacked archive (database plus a fixed allowance for the small files).
	MaxArchiveBytes = MaxDatabaseBytes + 256<<20
)

// FileLimit returns the size limit for the backup member name.
func FileLimit(name string) uint64 {
	if name == "gateway.db" {
		return MaxDatabaseBytes
	}
	return MaxFileBytes
}
