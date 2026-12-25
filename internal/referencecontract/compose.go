package referencecontract

import (
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Composition is a set of carrier observations reconciled for rendering. One
// composition renders at several sizes: Render turns its largest pasted
// references into links, in the order of References, and changes nothing else.
// Sizes are Unicode code points.
type Composition struct {
	winners    map[string]Carrier
	paths      []string
	references []PastedReference
}

// PastedReference is a direct reference whose text an unreduced rendering
// pastes in full. Several carriers can declare the same text: Obligations is
// the union of what they map to it, and DeclaredUnderReview holds as soon as
// one of them is a document under review, whichever carrier emits the text.
type PastedReference struct {
	Path                string
	Heading             string
	Revision            string
	Characters          int
	Obligations         []string
	DeclaredUnderReview bool
	key                 string
	span                string
}

// Target is the reference's path and exact heading, quoted.
func (r PastedReference) Target() string { return strconv.Quote(r.Path + "#" + r.Heading) }

// DocumentUnderReview is a strict carrier of the reviewed range. It is always
// a link: it is what the reviewer assesses, not authority to rely on.
type DocumentUnderReview struct {
	Path       string
	Revision   string
	Characters int
}

// Contribution is the size one pasted text adds to a rendering.
type Contribution struct {
	Name       string
	Characters int
}

// Compose reconciles observations of the same path, narrows assigned sections
// and decides which references are pasted.
func Compose(observations []Carrier) (*Composition, error) {
	winners, err := selectCarrierWinners(observations)
	if err != nil {
		return nil, err
	}
	if err := narrowAssignedSections(winners); err != nil {
		return nil, err
	}
	c := &Composition{winners: winners, paths: sortedCarrierPaths(winners)}
	c.references = c.pastedReferences()
	return c, nil
}

// References lists the pasted references in the order a reduction links them:
// largest first, ties broken by identity so equal inputs reduce alike.
func (c *Composition) References() []PastedReference { return c.references }

// DocumentsUnderReview lists the documents under review by path.
func (c *Composition) DocumentsUnderReview() []DocumentUnderReview {
	var documents []DocumentUnderReview
	for _, path := range c.paths {
		if carrier := c.winners[path]; carrier.underReview() {
			documents = append(documents, DocumentUnderReview{Path: path, Revision: carrier.Revision, Characters: utf8.RuneCountInString(carrier.Span)})
		}
	}
	return documents
}

// Contributions lists what a rendering with the first linked references as
// links still pastes, largest first.
func (c *Composition) Contributions(linked int) []Contribution {
	var pasted []Contribution
	for _, path := range c.paths {
		if carrier := c.winners[path]; !carrier.PointerOnly && !carrier.underReview() {
			pasted = append(pasted, Contribution{Name: strconv.Quote(path), Characters: utf8.RuneCountInString(carrier.Span)})
		}
	}
	for _, ref := range c.references[linked:] {
		pasted = append(pasted, Contribution{Name: ref.Target(), Characters: ref.Characters})
	}
	sort.SliceStable(pasted, func(i, j int) bool { return pasted[i].Characters > pasted[j].Characters })
	return pasted
}

// Render renders the resolved reference context with the first linked
// References as links.
func (c *Composition) Render(linked int) string {
	links := make(map[string]bool, linked)
	for _, ref := range c.references[:linked] {
		links[ref.key] = true
	}
	emitter := newReferenceEmitter(c.winners, links)
	emitter.planEmission(c.paths)
	var out strings.Builder
	for _, path := range c.paths {
		carrier := c.winners[path]
		writeCarrierBody(&out, path, carrier)
		emitter.writeCarrierReferences(&out, carrier)
	}
	return strings.TrimRight(out.String(), "\n")
}

func (c *Composition) pastedReferences() []PastedReference {
	emitter := newReferenceEmitter(c.winners, nil)
	emitter.planEmission(c.paths)
	index := make(map[string]int, len(emitter.emittedBy))
	var pasted []PastedReference
	for _, path := range c.paths {
		carrier := c.winners[path]
		if !carrier.pastesReferences() {
			continue
		}
		for _, ref := range carrier.Refs {
			key := refKey(ref)
			if _, emitted := emitter.emittedBy[key]; !emitted || !carrier.selects(ref) {
				continue
			}
			at, seen := index[key]
			if !seen {
				at = len(pasted)
				index[key] = at
				pasted = append(pasted, PastedReference{Path: ref.Path, Heading: ref.Heading, Revision: ref.Revision,
					Characters: utf8.RuneCountInString(ref.Span), key: key, span: ref.Span})
			}
			pasted[at].DeclaredUnderReview = pasted[at].DeclaredUnderReview || carrier.underReview()
			for _, obligation := range ref.Obligations {
				pasted[at].addObligation(obligation)
			}
		}
	}
	sort.SliceStable(pasted, func(i, j int) bool { return pasted[i].before(pasted[j]) })
	return pasted
}

func (r *PastedReference) addObligation(obligation string) {
	for _, known := range r.Obligations {
		if known == obligation {
			return
		}
	}
	r.Obligations = append(r.Obligations, obligation)
}

func (r PastedReference) before(other PastedReference) bool {
	if r.Characters != other.Characters {
		return r.Characters > other.Characters
	}
	if r.Path != other.Path {
		return r.Path < other.Path
	}
	if r.Heading != other.Heading {
		return r.Heading < other.Heading
	}
	return r.span < other.span
}
