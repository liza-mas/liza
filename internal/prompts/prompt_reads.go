package prompts

// RequiredReads holds installed skill names and shared reference filenames
// declared by the role templates that ran.
type RequiredReads struct {
	Skills           []string
	SharedReferences []string
}

// BuildRoleContextWithReads renders the ordinary role context and collects its
// mandatory reads on a copy of the input. The caller resolves them against
// the source corpus; rendering never needs that corpus on disk.
func BuildRoleContextWithReads(role string, sections []string, data *RoleContextData) (string, RequiredReads, error) {
	var reads RequiredReads
	if data != nil {
		copied := *data
		copied.requiredReads = &reads
		data = &copied
	}
	rendered, err := BuildRoleContext(role, sections, data)
	return rendered, reads, err
}

// RequireSkill names an installed skill in a mandatory prompt directive.
func (d *RoleContextData) RequireSkill(name string) string {
	if d.requiredReads != nil {
		d.requiredReads.Skills = append(d.requiredReads.Skills, name)
	}
	return name
}

// RequireReference names a mandatory shared reference. An optional label can
// spell out the contract name when that reads better than its filename.
func (d *RoleContextData) RequireReference(filename string, label ...string) string {
	if d.requiredReads != nil {
		d.requiredReads.SharedReferences = append(d.requiredReads.SharedReferences, filename)
	}
	if len(label) > 0 {
		return label[0]
	}
	return filename
}
