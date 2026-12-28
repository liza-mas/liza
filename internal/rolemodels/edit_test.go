package rolemodels

import (
	"errors"
	"testing"

	"github.com/liza-mas/liza/internal/roles"
)

func TestSetEntryChangesOnlyTheTarget(t *testing.T) {
	reviewer := Target{Type: roles.RoleTypeReviewer}
	second := Target{Role: "security-reviewer", Item: 2}
	for name, tc := range map[string]struct {
		data   string
		target Target
		entry  Entry
		want   string
	}{
		"flow entry keeps comments": {
			"# notes\ndefaults:\n  doer: {cli: claude, model: m1} # doers\n  reviewer: {cli: claude, model: m1} # keep me\n",
			reviewer, Entry{CLI: "codex"},
			"# notes\ndefaults:\n  doer: {cli: claude, model: m1} # doers\n  reviewer: {cli: codex} # keep me\n",
		},
		"block entry gains a model": {
			"defaults:\n  reviewer:\n    cli: claude # why\nroles:\n  coder: {cli: codex}\n",
			reviewer, Entry{CLI: "codex", Model: "m2"},
			"defaults:\n  reviewer:\n    cli: codex # why\n    model: m2\nroles:\n  coder: {cli: codex}\n",
		},
		"list item": {
			"roles:\n  # quorum\n  security-reviewer:\n    - {cli: codex} # first\n    - {cli: claude, model: m1} # second\n",
			second, Entry{CLI: "gemini"},
			"roles:\n  # quorum\n  security-reviewer:\n    - {cli: codex} # first\n    - {cli: gemini} # second\n",
		},
		"comment-only file": {
			"# notes\n#\n# roles:\n#   <role>: {cli: claude}",
			reviewer, Entry{CLI: "codex"},
			"# notes\n#\n# roles:\n#   <role>: {cli: claude}\ndefaults:\n  reviewer: {cli: codex}\n",
		},
		"absent section": {
			"defaults:\n  doer: {cli: claude}\n",
			Target{Role: "coder"}, Entry{CLI: "codex"},
			"defaults:\n  doer: {cli: claude}\nroles:\n  coder: {cli: codex}\n",
		},
		"section without a value": {
			"defaults:\nroles:\n  coder: {cli: codex}\n",
			reviewer, Entry{CLI: "codex"},
			"defaults:\n  reviewer: {cli: codex}\nroles:\n  coder: {cli: codex}\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := SetEntry([]byte(tc.data), tc.target, tc.entry)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Errorf("SetEntry() =\n%s\nwant\n%s", got, tc.want)
			}
		})
	}
}

func TestSetEntryRefuses(t *testing.T) {
	list := "defaults:\n  reviewer:\n    - {cli: codex}\n    - {cli: claude}\n"
	for name, tc := range map[string]struct {
		data   string
		target Target
	}{
		"list without an item":  {list, Target{Type: roles.RoleTypeReviewer}},
		"item out of range":     {list, Target{Type: roles.RoleTypeReviewer, Item: 3}},
		"item of a single one":  {"defaults:\n  reviewer: {cli: codex}\n", Target{Type: roles.RoleTypeReviewer, Item: 1}},
		"item of an absent one": {"", Target{Role: "code-reviewer", Item: 1}},
	} {
		if got, err := SetEntry([]byte(tc.data), tc.target, Entry{CLI: "gemini"}); err == nil {
			t.Errorf("%s: SetEntry() = %q, want a refusal", name, got)
		}
	}
	// One anchor feeds both defaults: changing one would change the other.
	shared := "defaults:\n  doer: &d {cli: claude}\n  reviewer: *d\n"
	for _, target := range []Target{{Type: roles.RoleTypeDoer}, {Type: roles.RoleTypeReviewer}} {
		if got, err := SetEntry([]byte(shared), target, Entry{CLI: "codex"}); !errors.Is(err, ErrNotEditable) {
			t.Errorf("SetEntry(%s) = %q, %v; want ErrNotEditable", target, got, err)
		}
	}
}
