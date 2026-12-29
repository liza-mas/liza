package paths

// DirectChecksDir returns the runtime directory holding, per task, the checks
// its sessions attempted themselves.
func (p LizaPaths) DirectChecksDir() string {
	return p.get("direct-checks")
}
