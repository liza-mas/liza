package prompts

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestRequiredReadsUseNormalRoleRender(t *testing.T) {
	root := t.TempDir()
	data := &RoleContextData{
		Role:        "code-planner",
		ProjectRoot: root,
		Worktree:    root,
		Description: "Optional navigation: ~/skills/shared/references/not-required.md",
	}
	sections := []string{"assigned-task", "master-decomposition-mandate"}
	plain, err := BuildRoleContext(data.Role, sections, data)
	if err != nil {
		t.Fatal(err)
	}
	withReads, reads, err := BuildRoleContextWithReads(data.Role, sections, data)
	if err != nil {
		t.Fatal(err)
	}
	if withReads != plain || !strings.Contains(plain, "not-required.md") {
		t.Fatal("measurement changed normal rendering or removed the optional reference")
	}
	if !slices.Equal(reads.SharedReferences, []string{"reference-first-authoring.md", "reference-first-authoring.md"}) {
		t.Errorf("shared references = %v; want the two required declarations only", reads.SharedReferences)
	}
	if !slices.Equal(reads.Skills, []string{"systemic-thinking"}) || data.requiredReads != nil {
		t.Errorf("skills = %v, caller received collector = %t", reads.Skills, data.requiredReads != nil)
	}
}

var (
	readDeclaration = regexp.MustCompile(`\{\{-?[ \t]*\.(?:RequireSkill|RequireReference)\b[^{}]*\}\}`)
	readNameToken   = regexp.MustCompile(`[A-Za-z0-9._-]+`)
	commonSkillName = regexp.MustCompile(`(?i)\bskills?:[ \t]*(testing|debugging)\b`)
)

func undeclaredReads(line string, readNames map[string]bool) []string {
	prose := readDeclaration.ReplaceAllString(line, " ")
	var names []string
	for _, token := range readNameToken.FindAllString(prose, -1) {
		name := strings.TrimRight(token, ".")
		if readNames[name] && name != "testing" && name != "debugging" {
			names = append(names, name)
		}
	}
	for _, match := range commonSkillName.FindAllStringSubmatch(prose, -1) {
		names = append(names, match[1])
	}
	if strings.Contains(prose, "Reference-First Authoring contract") {
		names = append(names, "reference-first-authoring.md")
	}
	return names
}

func TestUndeclaredReadsRecognizesNamesAcrossPhrasings(t *testing.T) {
	names := map[string]bool{"acceptance-evidence.md": true, "epic-writing": true, "testing": true}
	cases := []struct {
		line string
		want []string
	}{
		{"Ground your judgment in acceptance-evidence.md.", []string{"acceptance-evidence.md"}},
		{"The required method is epic-writing.", []string{"epic-writing"}},
		{"Invoke skill: testing.", []string{"testing"}},
		{"Ordinary prose about testing is fine.", nil},
		{`Follow {{.RequireReference "acceptance-evidence.md"}} and {{.RequireSkill "epic-writing"}}.`, nil},
	}
	for _, tc := range cases {
		if got := undeclaredReads(tc.line, names); !slices.Equal(got, tc.want) {
			t.Errorf("%q: got %v, want %v", tc.line, got, tc.want)
		}
	}
}

func TestRoleTemplatesDeclareRequiredReads(t *testing.T) {
	// Scan source as well as running the role fixture: a conditional branch
	// that is absent from the fixture can still impose a required read.
	corpus := filepath.Join("..", "..", "skills")
	skills, err := os.ReadDir(corpus)
	if err != nil {
		t.Fatal(err)
	}
	refs, err := os.ReadDir(filepath.Join(corpus, "shared", "references"))
	if err != nil {
		t.Fatal(err)
	}
	names := make(map[string]bool)
	for _, entry := range skills {
		if entry.IsDir() {
			if _, err := os.Stat(filepath.Join(corpus, entry.Name(), "SKILL.md")); err == nil {
				names[entry.Name()] = true
			} else if !os.IsNotExist(err) {
				t.Fatal(err)
			}
		}
	}
	for _, entry := range refs {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".md") {
			names[entry.Name()] = true
		}
	}

	exemptions := map[string]string{
		"templates/blocks/implementation_phase.tmpl:Worked examples (shared file, missing decision, falsifiable check), if you need one: ~/{{globalDirName}}/skills/shared/references/code-planning-examples.md.": "optional worked examples",
		"templates/base_prompt.tmpl:invoke skill: lesson-capture before moving on.":                                              "conditional environment recovery outside the role reading budget",
		"templates/blocks/review_instructions.tmpl:USER-STORY ANTI-PATTERNS (from user-story-writing skill):":                    "source attribution, with the required invocation separately declared",
		"templates/blocks/master_decomposition_review.tmpl:the review. Reject the output if missing systemic-thinking evidence.": "requires evidence, with the required invocation separately declared",
	}
	matched := make(map[string]bool)
	for _, templates := range []fs.FS{templatesFS, blocksFS} {
		err := fs.WalkDir(templates, "templates", func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			content, err := fs.ReadFile(templates, path)
			if err != nil {
				return err
			}
			for index, line := range strings.Split(string(content), "\n") {
				if bare := undeclaredReads(line, names); len(bare) > 0 {
					exemption := path + ":" + strings.TrimSpace(line)
					if exemptions[exemption] != "" {
						matched[exemption] = true
						continue
					}
					t.Errorf("%s:%d: declare required reads through the template operation or explain optional navigation: %v", path, index+1, bare)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for exemption, reason := range exemptions {
		if !matched[exemption] {
			t.Errorf("unused template exemption %q (%s)", exemption, reason)
		}
	}
}
