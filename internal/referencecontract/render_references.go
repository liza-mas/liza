package referencecontract

import (
	"fmt"
	"strconv"
	"strings"
)

// referenceEmitter renders the direct references of the selected carriers and
// owns the once-only state shared across them.
type referenceEmitter struct {
	winners map[string]Carrier
	// emittedBy names the carrier that emits each reference in full, decided
	// before rendering so an elided carrier that sorts earlier can point at it.
	emittedBy map[string]string
	// linkedBy names the carrier that emits the link of each reference a
	// reduction turned from pasted text into a link.
	linkedBy map[string]string
	links    map[string]bool
	required map[string]bool
	// hasLinks holds when some context of this rendering is a link. A pointer
	// to a drifted text that nothing pastes then says so (pointerNote); without
	// links it keeps the wording it always had.
	hasLinks     bool
	seenRefs     map[string]bool
	seenPointers map[string]bool
	// The text slot is keyed on content, but a drifted reference owes its
	// disclosure even when another carrier pinned the same text at a current
	// revision; seenNotes tracks those disclosures separately so neither
	// emission swallows the other.
	seenNotes map[string]bool
}

// newReferenceEmitter prepares an emission in which the references named by
// links, keyed by refKey, are links instead of pasted text.
func newReferenceEmitter(winners map[string]Carrier, links map[string]bool) *referenceEmitter {
	required := make(map[string]bool)
	hasLinks := len(links) > 0
	for _, carrier := range winners {
		if carrier.underReview() {
			hasLinks = true
			for _, ref := range carrier.Refs {
				required[refKey(ref)] = true
			}
		}
	}
	return &referenceEmitter{
		winners:      winners,
		emittedBy:    make(map[string]string),
		linkedBy:     make(map[string]string),
		links:        links,
		required:     required,
		hasLinks:     hasLinks,
		seenRefs:     make(map[string]bool),
		seenPointers: make(map[string]bool),
		seenNotes:    make(map[string]bool),
	}
}

// containedIn reports whether the reference's section is already inlined in
// the full carrier at its path. Identity is the rendered section, not the file
// blob: freshness admits a reference whose section is unchanged while the rest
// of its file moved (ADR-0133), so blob equality would miss real duplicates.
func (e *referenceEmitter) containedIn(ref Reference) bool {
	inlined, ok := e.winners[ref.Path]
	return ok && !inlined.PointerOnly && !inlined.underReview() && strings.Contains(inlined.Span, ref.Span)
}

// heldUnderReview reports whether the reference's text is part of a document
// under review, which is linked and never pasted.
func (e *referenceEmitter) heldUnderReview(ref Reference) bool {
	document, ok := e.winners[ref.Path]
	return ok && document.underReview() && strings.Contains(document.Span, ref.Span)
}

// planEmission decides, over the sorted paths, which carrier emits each
// reference in full, or as its link when a reduction linked it.
func (e *referenceEmitter) planEmission(paths []string) {
	for _, path := range paths {
		carrier := e.winners[path]
		if !carrier.pastesReferences() {
			continue
		}
		for _, ref := range carrier.Refs {
			if !carrier.selects(ref) {
				continue
			}
			key := refKey(ref)
			emitters := e.emittedBy
			if e.links[key] {
				emitters = e.linkedBy
			}
			if _, done := emitters[key]; done {
				continue
			}
			if e.containedIn(ref) || e.heldUnderReview(ref) {
				continue
			}
			emitters[key] = path
		}
	}
}

// refView carries what each emission branch derives from one reference.
type refView struct {
	ref     Reference
	key     string
	note    string
	noteKey string
	target  string
}

func newRefView(ref Reference) refView {
	key := refKey(ref)
	return refView{
		ref:     ref,
		key:     key,
		note:    driftNote(ref),
		noteKey: key + "\x00" + ref.PinnedRevision,
		target:  strconv.Quote(ref.Path + "#" + ref.Heading),
	}
}

// writeCarrierReferences renders one carrier's references in declaration
// order, then the footer naming the ones a section-only carrier left unselected.
func (e *referenceEmitter) writeCarrierReferences(out *strings.Builder, carrier Carrier) {
	var unselectedIDs []string
	for _, ref := range carrier.Refs {
		view := newRefView(ref)
		// Compact navigation routes unselected spans through their carrier's
		// declaration. It does not consume a full-emission slot, and each
		// freshness disclosure still names the reference and its real pin.
		if carrier.PointerOnly || !carrier.selects(ref) {
			if carrier.SectionOnly {
				unselectedIDs = append(unselectedIDs, strconv.Quote(ref.ID))
			}
			e.writeNavigationPointer(out, view)
			continue
		}
		if e.seenRefs[view.key] {
			e.writeRepeatedDisclosure(out, view)
			continue
		}
		e.writeFirstEmission(out, carrier, view)
	}
	writeUnselectedFooter(out, unselectedIDs)
}

// writeNavigationPointer discloses drift of a reference the carrier does not inline.
func (e *referenceEmitter) writeNavigationPointer(out *strings.Builder, v refView) {
	if v.note == "" || e.seenNotes[v.noteKey] {
		return
	}
	fmt.Fprintf(out, "DIRECT REFERENCE %s @ %s — not inlined; read with git show %s if needed; %s\n",
		v.target, v.ref.Revision, shellQuote(v.ref.Revision+":"+v.ref.Path), linkNote(v.note))
	e.seenNotes[v.noteKey] = true
}

// writeRepeatedDisclosure emits, for a reference whose text is already
// emitted, only its drift disclosure, once.
func (e *referenceEmitter) writeRepeatedDisclosure(out *strings.Builder, v refView) {
	if v.note == "" || e.seenNotes[v.noteKey] {
		return
	}
	e.seenNotes[v.noteKey] = true
	var where string
	switch emitter, emitted := e.emittedBy[v.key]; {
	case e.containedIn(v.ref):
		where = withNote("inlined in this context as CARRIER "+strconv.Quote(v.ref.Path), v.note)
	case e.heldUnderReview(v.ref):
		where = withNote("in a document under review; linked, not pasted", linkNote(v.note))
	case e.linkedBy[v.key] != "":
		where = linkNote(v.note) + "; same text linked in this context under " + e.label(e.linkedBy[v.key])
	case emitted:
		where = v.note + "; same text inlined in this context under " + e.label(emitter)
	default:
		where = withNote("not inlined; read with git show "+shellQuote(v.ref.Revision+":"+v.ref.Path)+" if needed", e.pointerNote(v.note))
	}
	fmt.Fprintf(out, "DIRECT REFERENCE %s @ %s — %s\n", v.target, v.ref.Revision, where)
}

// label names the carrier a line points at the way its own header does.
func (e *referenceEmitter) label(path string) string {
	if e.winners[path].underReview() {
		return "DOCUMENT UNDER REVIEW " + strconv.Quote(path)
	}
	return "CARRIER " + strconv.Quote(path)
}

// writeLink renders a reference as a link: its path, heading and the revision
// its text was read at, and no read command. where says what the text is part
// of, if anything. A reference the work under review declares is marked for
// the reviewer, whichever carrier emits the link.
func (e *referenceEmitter) writeLink(out *strings.Builder, v refView, where string) {
	e.seenRefs[v.key], e.seenNotes[v.noteKey] = true, true
	link := where + "linked, not pasted"
	if e.required[v.key] {
		link += "; REQUIRED: declared by the work under review"
	}
	fmt.Fprintf(out, "DIRECT REFERENCE %s @ %s — %s\n", v.target, v.ref.Revision, withNote(link, linkNote(v.note)))
}

// writeFirstEmission renders a reference whose text has not been emitted yet:
// as a pointer to the carrier containing it, as an elided pointer, as a link,
// or in full.
func (e *referenceEmitter) writeFirstEmission(out *strings.Builder, carrier Carrier, v refView) {
	if e.containedIn(v.ref) {
		e.seenRefs[v.key], e.seenNotes[v.noteKey] = true, true
		fmt.Fprintf(out, "DIRECT REFERENCE %s @ %s — %s\n", v.target, v.ref.Revision,
			withNote("inlined in this context as CARRIER "+strconv.Quote(v.ref.Path), v.note))
		return
	}
	if e.heldUnderReview(v.ref) {
		e.writeLink(out, v, "in a document under review; ")
		return
	}
	if carrier.ElideRefs {
		e.writeElidedReference(out, v)
		return
	}
	if e.links[v.key] {
		e.writeLink(out, v, "")
		return
	}
	e.seenRefs[v.key], e.seenNotes[v.noteKey] = true, true
	if v.note != "" {
		fmt.Fprintf(out, "DIRECT REFERENCE %s @ %s — %s\n%s", v.target, v.ref.Revision, v.note, v.ref.Span)
	} else {
		fmt.Fprintf(out, "DIRECT REFERENCE %s @ %s\n%s", v.target, v.ref.Revision, v.ref.Span)
	}
	if !strings.HasSuffix(v.ref.Span, "\n") {
		out.WriteByte('\n')
	}
}

// writeElidedReference renders a reference of an ancestor carrier as a
// one-line pointer: to the carrier inlining it in full when one does,
// to the one linking it, otherwise to its pinned revision.
func (e *referenceEmitter) writeElidedReference(out *strings.Builder, v refView) {
	where, note := "", v.note
	if emitter, ok := e.emittedBy[v.key]; ok {
		where = "inlined in this context under " + e.label(emitter)
	} else if emitter, ok := e.linkedBy[v.key]; ok {
		where, note = "linked in this context under "+e.label(emitter), linkNote(note)
	}
	if where != "" {
		if !e.seenPointers[v.noteKey] {
			e.seenPointers[v.noteKey], e.seenNotes[v.noteKey] = true, true
			fmt.Fprintf(out, "DIRECT REFERENCE %s @ %s — %s\n", v.target, v.ref.Revision, withNote(where, note))
		}
		return
	}
	e.seenRefs[v.key], e.seenNotes[v.noteKey] = true, true
	fmt.Fprintf(out, "DIRECT REFERENCE %s @ %s — %s\n", v.target, v.ref.Revision,
		withNote("not inlined; read with git show "+shellQuote(v.ref.Revision+":"+v.ref.Path)+" if needed", e.pointerNote(v.note)))
}

// pointerNote is the drift notice of a reference the rendering pastes nowhere.
func (e *referenceEmitter) pointerNote(note string) string {
	if e.hasLinks {
		return linkNote(note)
	}
	return note
}

func writeUnselectedFooter(out *strings.Builder, unselectedIDs []string) {
	if len(unselectedIDs) > 0 {
		fmt.Fprintf(out, "UNSELECTED DIRECT REFERENCE IDS: %s — pointers via this carrier's Source References above\n", strings.Join(unselectedIDs, ", "))
	}
}
