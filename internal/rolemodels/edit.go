package rolemodels

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"

	"gopkg.in/yaml.v3"

	"github.com/liza-mas/liza/internal/roles"
)

// Target names the models.yaml value one switch changes: a role's own entry, or
// the default of a role type.
type Target struct {
	// Role is the role whose own entry is meant; empty for a default.
	Role string
	// Type is doer or reviewer, for a default.
	Type roles.RoleType
	// Item is the 1-based item of an entry list; 0 for a single entry.
	Item int
}

// String is the target's path in models.yaml.
func (t Target) String() string {
	section, key := t.path()
	if t.Item > 0 {
		return fmt.Sprintf("%s.%s item %d", section, key, t.Item)
	}
	return section + "." + key
}

func (t Target) path() (section, key string) {
	if t.Role != "" {
		return "roles", t.Role
	}
	return "defaults", string(t.Type)
}

func (t Target) selection(f File) (Selection, bool) {
	if t.Role != "" {
		s, ok := f.Roles[t.Role]
		return s, ok
	}
	s := f.Defaults.Doer
	if t.Type == roles.RoleTypeReviewer {
		s = f.Defaults.Reviewer
	}
	if s == nil {
		return Selection{}, false
	}
	return *s, true
}

// Entry returns the target's current entry, the zero Entry when the file has
// none. A list needs an item in range, and a single entry takes none.
func (t Target) Entry(f File) (Entry, error) {
	s, ok := t.selection(f)
	switch {
	case (!ok || !s.List) && t.Item != 0:
		return Entry{}, fmt.Errorf("%s is not an entry list, so it takes no item", Target{Role: t.Role, Type: t.Type})
	case !ok:
		return Entry{}, nil
	case !s.List:
		return s.First(), nil
	case t.Item < 1 || t.Item > len(s.Items):
		return Entry{}, fmt.Errorf("%s is a list of %d entries: name the one to change, from 1 to %d", Target{Role: t.Role, Type: t.Type}, len(s.Items), len(s.Items))
	}
	return s.Items[t.Item-1], nil
}

// ErrNotEditable reports a models.yaml whose layout (an anchor shared by several
// entries, a merge key) does not allow changing one entry alone.
var ErrNotEditable = errors.New("the file's layout does not allow changing this entry alone; edit it by hand")

// SetEntry returns data with the target's entry replaced. Every other entry and
// the comments are kept, which is checked by reading the result back.
func SetEntry(data []byte, target Target, entry Entry) ([]byte, error) {
	before, err := Parse(data)
	if err != nil {
		return nil, err
	}
	if _, err := target.Entry(before); err != nil {
		return nil, err
	}
	edited, err := editEntry(data, target, entry)
	if err != nil {
		return nil, err
	}
	after, err := Parse(edited)
	if err != nil || !reflect.DeepEqual(entries(after), entries(withEntry(before, target, entry))) {
		return nil, ErrNotEditable
	}
	return edited, nil
}

func editEntry(data []byte, target Target, entry Entry) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	section, key := target.path()
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		// No entry yet, so perhaps only comments, which decoding drops: append.
		text, err := encodeYAML(map[string]map[string]*yaml.Node{section: {key: entryNode(entry)}})
		if err != nil {
			return nil, err
		}
		if len(data) > 0 && !bytes.HasSuffix(data, []byte("\n")) {
			data = append(bytes.Clone(data), '\n')
		}
		return append(bytes.Clone(data), text...), nil
	}
	parent := childMapping(doc.Content[0], section)
	value := mapValue(parent, key)
	switch {
	case value == nil:
		parent.Content = append(parent.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: key}, entryNode(entry))
	case target.Item > 0 && value.Kind == yaml.SequenceNode:
		setEntryNode(value.Content[target.Item-1], entry)
	default:
		setEntryNode(value, entry)
	}
	return encodeYAML(&doc)
}

func encodeYAML(value any) ([]byte, error) {
	var out bytes.Buffer
	encoder := yaml.NewEncoder(&out)
	encoder.SetIndent(2)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	err := encoder.Close()
	return out.Bytes(), err
}

// childMapping returns the mapping under key, creating it when it is absent or
// written without a value.
func childMapping(node *yaml.Node, key string) *yaml.Node {
	if child := mapValue(node, key); child != nil {
		if child.Kind == yaml.ScalarNode {
			*child = yaml.Node{Kind: yaml.MappingNode, HeadComment: child.HeadComment, LineComment: child.LineComment, FootComment: child.FootComment}
		}
		return child
	}
	child := &yaml.Node{Kind: yaml.MappingNode}
	node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: key}, child)
	return child
}

func mapValue(node *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}

func entryNode(entry Entry) *yaml.Node {
	node := &yaml.Node{Kind: yaml.MappingNode, Style: yaml.FlowStyle}
	setEntryNode(node, entry)
	return node
}

// setEntryNode writes entry into node, keeping the comments of what stays.
func setEntryNode(node *yaml.Node, entry Entry) {
	setMapValue(node, "cli", entry.CLI)
	if entry.Model != "" {
		setMapValue(node, "model", entry.Model)
		return
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == "model" {
			node.Content = append(node.Content[:i], node.Content[i+2:]...)
			return
		}
	}
}

func setMapValue(node *yaml.Node, key, value string) {
	child := mapValue(node, key)
	if child == nil {
		child = &yaml.Node{Kind: yaml.ScalarNode}
		node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: key}, child)
	}
	child.SetString(value)
}

// withEntry is f with the target's entry replaced.
func withEntry(f File, target Target, entry Entry) File {
	s, ok := target.selection(f)
	if !ok {
		s = Selection{Items: []Entry{{}}}
	}
	s.Items = append([]Entry{}, s.Items...)
	s.Items[max(target.Item-1, 0)] = entry
	if target.Role == "" {
		if target.Type == roles.RoleTypeReviewer {
			f.Defaults.Reviewer = &s
		} else {
			f.Defaults.Doer = &s
		}
		return f
	}
	own := map[string]Selection{target.Role: s}
	for role, selection := range f.Roles {
		if role != target.Role {
			own[role] = selection
		}
	}
	f.Roles = own
	return f
}

// entries lists a file's selections by path, so that an empty section equals an
// absent one.
func entries(f File) map[string]Selection {
	out := map[string]Selection{}
	for role, s := range f.Roles {
		out["roles."+role] = s
	}
	if f.Defaults.Doer != nil {
		out["defaults.doer"] = *f.Defaults.Doer
	}
	if f.Defaults.Reviewer != nil {
		out["defaults.reviewer"] = *f.Defaults.Reviewer
	}
	return out
}
