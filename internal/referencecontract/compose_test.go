package referencecontract

import (
	"reflect"
	"strings"
	"testing"
)

func mustCompose(t *testing.T, carriers ...Carrier) *Composition {
	t.Helper()
	composition, err := Compose(carriers)
	if err != nil {
		t.Fatalf("Compose: %v", err)
	}
	return composition
}

func targets(references []PastedReference) []string {
	names := make([]string, len(references))
	for i, ref := range references {
		names[i] = ref.Target()
	}
	return names
}

// referenceLines returns the output lines that name the target.
func referenceLines(out, target string) []string {
	var lines []string
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "DIRECT REFERENCE "+target) {
			lines = append(lines, line)
		}
	}
	return lines
}

// The order is by characters, not bytes, then by identity, whatever order the
// carriers were observed in.
func TestCompositionReferencesAreOrderedLargestFirst(t *testing.T) {
	t.Parallel()

	plain := Reference{ID: "a", Path: "s.md", Heading: "Plain", Revision: "r", Span: "## Plain\n" + strings.Repeat("x", 40) + "\n"}
	accents := Reference{ID: "b", Path: "s.md", Heading: "Accents", Revision: "r", Span: "## Accents\n" + strings.Repeat("é", 30) + "\n"}
	tieB := Reference{ID: "c", Path: "s.md", Heading: "Tie B", Revision: "r", Span: "## Tie B\nxx\n"}
	tieA := Reference{ID: "d", Path: "s.md", Heading: "Tie A", Revision: "r", Span: "## Tie A\nxx\n"}
	first := Carrier{Path: "a.md", Span: "a\n", Revision: "h", Class: CarrierParent, BlobOID: "a", Refs: []Reference{tieB, accents}}
	second := Carrier{Path: "b.md", Span: "b\n", Revision: "h", Class: CarrierParent, BlobOID: "b", Refs: []Reference{tieA, plain}}

	want := []string{`"s.md#Plain"`, `"s.md#Accents"`, `"s.md#Tie A"`, `"s.md#Tie B"`}
	forward, backward := mustCompose(t, first, second), mustCompose(t, second, first)
	if got := targets(forward.References()); !reflect.DeepEqual(got, want) {
		t.Fatalf("References() = %v, want %v", got, want)
	}
	for linked := range len(want) + 1 {
		if forward.Render(linked) != backward.Render(linked) {
			t.Errorf("rendering with %d links depends on observation order", linked)
		}
	}
}

// A link gives the path, heading and revision of the text it replaces, keeps
// the drift notice reworded for text that is not shown, and names no command
// to read it.
func TestCompositionLinkIdentifiesTheResolvedText(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		ref  Reference
		want string
	}{
		{"unchanged", Reference{Path: "s.md", Heading: "Sec", Revision: "pin", Span: "## Sec\nTEXT\n"},
			`DIRECT REFERENCE "s.md#Sec" @ pin — linked, not pasted`},
		{"drifted", Reference{Path: "s.md", Heading: "Sec", Revision: "head", PinnedRevision: "pin", Span: "## Sec\nTEXT\n"},
			`DIRECT REFERENCE "s.md#Sec" @ head — linked, not pasted; section changed since its pinned revision pin; `},
		{"unresolvable", Reference{Path: "s.md", Heading: "Sec", Revision: "pin", PinnedRevision: "pin", Unresolved: "heading not found", Span: "## Sec\nTEXT\n"},
			`DIRECT REFERENCE "s.md#Sec" @ pin — linked, not pasted; section no longer resolves at integration HEAD (heading not found)`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			composition := mustCompose(t, Carrier{Path: "a.md", Span: "a\n", Revision: "h", Class: CarrierParent, BlobOID: "a", Refs: []Reference{tc.ref}})
			if pasted := composition.Render(0); !strings.Contains(pasted, "TEXT") {
				t.Fatalf("unreduced rendering lost the text:\n%s", pasted)
			}
			linked := composition.Render(1)
			lines := referenceLines(linked, `"s.md#Sec"`)
			if len(lines) != 1 || !strings.HasPrefix(lines[0], tc.want) {
				t.Fatalf("link = %q, want one line starting %q", lines, tc.want)
			}
			for _, forbidden := range []string{"TEXT", "git show", "text shown", "REQUIRED"} {
				if strings.Contains(linked, forbidden) {
					t.Errorf("linked rendering contains %q:\n%s", forbidden, linked)
				}
			}
			if keepsDiff := strings.Contains(lines[0], "git diff 'pin' 'head' -- 's.md'"); keepsDiff != (tc.name == "drifted") {
				t.Errorf("git diff in the link = %t for %s: %s", keepsDiff, tc.name, lines[0])
			}
		})
	}
}

// A document under review is a header line at any size; a reference to text it
// holds is a link into it, whoever declares it, and one to an older text of it
// is inherited authority and stays pasted.
func TestCompositionDocumentUnderReviewIsNeverPasted(t *testing.T) {
	t.Parallel()

	held := Reference{ID: "held", Path: "design.md", Heading: "Part", Revision: "review", Span: "## Part\nNEW PART\n"}
	older := Reference{ID: "older", Path: "design.md", Heading: "Part", Revision: "old", Span: "## Part\nOLD PART\n"}
	composition := mustCompose(t,
		Carrier{Path: "design.md", Span: "# Design\n\n## Part\nNEW PART\n", Revision: "review", Class: CarrierReview, BlobOID: "d"},
		Carrier{Path: "other.md", Span: "# Other\nOTHER BODY\n", Revision: "review", Class: CarrierReview, BlobOID: "o", Refs: []Reference{held}},
		Carrier{Path: "parent.md", Span: "# Parent\n", Revision: "h", Class: CarrierParent, BlobOID: "p", Refs: []Reference{older}})
	out := composition.Render(0)

	for _, want := range []string{
		`DOCUMENT UNDER REVIEW "design.md" @ review — linked, not pasted`,
		`DOCUMENT UNDER REVIEW "other.md" @ review — linked, not pasted`,
		`DIRECT REFERENCE "design.md#Part" @ review — in a document under review; linked, not pasted; REQUIRED`,
		"OLD PART",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("rendering lacks %q:\n%s", want, out)
		}
	}
	for _, forbidden := range []string{"NEW PART", "OTHER BODY", "inlined in this context"} {
		if strings.Contains(out, forbidden) {
			t.Errorf("rendering contains %q:\n%s", forbidden, out)
		}
	}
	if got, want := composition.DocumentsUnderReview(), []DocumentUnderReview{{"design.md", "review", 27}, {"other.md", "review", 19}}; !reflect.DeepEqual(got, want) {
		t.Errorf("DocumentsUnderReview() = %+v, want %+v", got, want)
	}
	if got := targets(composition.References()); !reflect.DeepEqual(got, []string{`"design.md#Part"`}) {
		t.Errorf("References() = %v, want only the older text", got)
	}
}

// An ancestor's pointer to a reference follows it: "inlined" while the text is
// pasted, "linked" once it is a link.
func TestCompositionAncestorPointerFollowsALinkedReference(t *testing.T) {
	t.Parallel()

	ref := Reference{ID: "s", Path: "s.md", Heading: "Sec", Revision: "r", Span: "## Sec\nTEXT\n"}
	composition := mustCompose(t,
		Carrier{Path: "a-epic.md", Span: "epic\n", Revision: "h", Class: CarrierScalar, BlobOID: "e", ElideRefs: true, Refs: []Reference{ref}},
		Carrier{Path: "b-plan.md", Span: "plan\n", Revision: "h", Class: CarrierScalar, BlobOID: "p", Refs: []Reference{ref}})

	if lines := referenceLines(composition.Render(0), `"s.md#Sec"`); len(lines) != 2 || !strings.HasSuffix(lines[0], `inlined in this context under CARRIER "b-plan.md"`) {
		t.Fatalf("unreduced lines = %q", lines)
	}
	lines := referenceLines(composition.Render(1), `"s.md#Sec"`)
	if len(lines) != 2 || !strings.HasSuffix(lines[0], `linked in this context under CARRIER "b-plan.md"`) || !strings.HasSuffix(lines[1], "linked, not pasted") {
		t.Fatalf("reduced lines = %q", lines)
	}
}

// Carriers that declare the same text at different pins share one link. The
// parent sorts first and its copy drifted, yet the link is REQUIRED because a
// document under review declares the text too; the obligations of both are
// kept, and so is the parent's drift notice.
func TestCompositionSharedReferenceMergesItsDeclarations(t *testing.T) {
	t.Parallel()

	const span = "## Sec\nSHARED TEXT\n"
	inherited := Reference{ID: "s", Path: "s.md", Heading: "Sec", Revision: "head", PinnedRevision: "old-pin", Span: span, Obligations: []string{"P-1", "BOTH"}}
	declared := Reference{ID: "t", Path: "s.md", Heading: "Sec", Revision: "new-pin", Span: span, Obligations: []string{"BOTH", "D-1"}}
	for _, tc := range []struct{ parent, document string }{{"a.md", "b.md"}, {"b.md", "a.md"}} {
		t.Run("parent "+tc.parent, func(t *testing.T) {
			t.Parallel()
			composition := mustCompose(t,
				Carrier{Path: tc.parent, Span: "parent\n", Revision: "h", Class: CarrierParent, BlobOID: "p", Refs: []Reference{inherited}},
				Carrier{Path: tc.document, Span: "design\n", Revision: "review", Class: CarrierReview, BlobOID: "d", Refs: []Reference{declared}})

			references := composition.References()
			if len(references) != 1 || !references[0].DeclaredUnderReview {
				t.Fatalf("References() = %+v, want one, declared under review", references)
			}
			obligations := map[string]int{}
			for _, id := range references[0].Obligations {
				obligations[id]++
			}
			if want := map[string]int{"P-1": 1, "BOTH": 1, "D-1": 1}; !reflect.DeepEqual(obligations, want) {
				t.Errorf("obligations = %v, want %v", references[0].Obligations, want)
			}
			out := composition.Render(1)
			if strings.Contains(out, "SHARED TEXT") {
				t.Errorf("linked text still pasted:\n%s", out)
			}
			if got := strings.Count(out, "REQUIRED: declared by the work under review"); got != 1 {
				t.Errorf("REQUIRED marks = %d, want 1:\n%s", got, out)
			}
			if got := strings.Count(out, "section changed since its pinned revision old-pin"); got != 1 {
				t.Errorf("drift notices = %d, want 1:\n%s", got, out)
			}
			if strings.Contains(out, "inlined in this context") || strings.Contains(out, "text shown") {
				t.Errorf("a line claims the linked text is in the prompt:\n%s", out)
			}
		})
	}
}

// Contributions names what a rendering still pastes, so a blocked prompt names
// documents that can be shortened and never the linked work under review.
func TestCompositionContributionsFollowTheReduction(t *testing.T) {
	t.Parallel()

	composition := mustCompose(t,
		Carrier{Path: "design.md", Span: strings.Repeat("d", 500), Revision: "review", Class: CarrierReview, BlobOID: "d"},
		Carrier{Path: "epic.md", Span: strings.Repeat("e", 400), Revision: "h", Class: CarrierScalar, BlobOID: "e", PointerOnly: true},
		Carrier{Path: "story.md", Span: strings.Repeat("é", 50), Revision: "h", Class: CarrierParent, BlobOID: "s", Refs: []Reference{
			{ID: "a", Path: "s.md", Heading: "Big", Revision: "r", Span: strings.Repeat("b", 90)},
			{ID: "b", Path: "s.md", Heading: "Small", Revision: "r", Span: strings.Repeat("s", 10)},
		}})

	if got, want := composition.Contributions(0), []Contribution{{`"s.md#Big"`, 90}, {`"story.md"`, 50}, {`"s.md#Small"`, 10}}; !reflect.DeepEqual(got, want) {
		t.Errorf("Contributions(0) = %v, want %v", got, want)
	}
	if got, want := composition.Contributions(1), []Contribution{{`"story.md"`, 50}, {`"s.md#Small"`, 10}}; !reflect.DeepEqual(got, want) {
		t.Errorf("Contributions(1) = %v, want %v", got, want)
	}
}

// A drifted reference that only ancestors declare is pasted nowhere. Once the
// rendering has links its pointers say so, for the first one and for one that
// repeats the text at another pin, and keep the pin and the comparison. A
// rendering without links keeps the wording it always had.
func TestCompositionAncestorDriftPointersAreTrue(t *testing.T) {
	t.Parallel()

	drifted := func(pin string) Reference {
		return Reference{ID: "m", Path: "s.md", Heading: "Moved", Revision: "head", PinnedRevision: pin, Span: "## Moved\nCURRENT\n"}
	}
	gone := Reference{ID: "g", Path: "s.md", Heading: "Gone", Revision: "pin-1", PinnedRevision: "pin-1", Unresolved: "heading not found", Span: "## Gone\nOLD\n"}
	ancestors := []Carrier{
		{Path: "a.md", Span: "a\n", Revision: "h", Class: CarrierParent, BlobOID: "a", ElideRefs: true, Refs: []Reference{drifted("pin-1"), gone}},
		{Path: "b.md", Span: "b\n", Revision: "h", Class: CarrierParent, BlobOID: "b", ElideRefs: true, Refs: []Reference{drifted("pin-2")}},
	}
	other := Reference{ID: "o", Path: "s.md", Heading: "Other", Revision: "r", Span: "## Other\nOTHER\n"}
	plan := Carrier{Path: "c.md", Span: "c\n", Revision: "h", Class: CarrierParent, BlobOID: "c", Refs: []Reference{other}}
	design := Carrier{Path: "d.md", Span: "d\n", Revision: "review", Class: CarrierReview, BlobOID: "d"}

	unlinked := mustCompose(t, append(ancestors[:2:2], plan)...)
	if out := unlinked.Render(0); strings.Count(out, "current text shown") != 2 || strings.Count(out, "pinned text shown") != 1 {
		t.Errorf("a rendering without links changed its wording:\n%s", out)
	}
	for name, out := range map[string]string{
		"reduced":               unlinked.Render(1),
		"document under review": mustCompose(t, append(ancestors[:2:2], design)...).Render(0),
	} {
		moved, goneLines := referenceLines(out, `"s.md#Moved"`), referenceLines(out, `"s.md#Gone"`)
		if len(moved) != 2 || len(goneLines) != 1 {
			t.Fatalf("%s: pointers = %q, %q", name, moved, goneLines)
		}
		for i, pin := range []string{"pin-1", "pin-2"} {
			if !strings.Contains(moved[i], "section changed since its pinned revision "+pin) || !strings.Contains(moved[i], "git diff '"+pin+"' 'head' -- 's.md'") {
				t.Errorf("%s: pointer lost its pin or comparison: %s", name, moved[i])
			}
		}
		if !strings.Contains(goneLines[0], "no longer resolves at integration HEAD (heading not found)") || strings.Contains(out, "text shown") {
			t.Errorf("%s: a pointer claims text that is not there:\n%s", name, out)
		}
	}
}
