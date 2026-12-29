package git

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// WorkingContent identifies the files of a checkout: a commit, and the version
// of every path that differs from it. Git-ignored files are not part of it.
type WorkingContent struct {
	Head string `json:"head"`
	// Changes maps each uncommitted path to the version of its working file.
	Changes map[string]string `json:"changes,omitempty"`
	// Untracked lists the paths of Changes that git does not track.
	Untracked []string `json:"untracked,omitempty"`
}

// WorkingContent reads the content of the checkout holding dir, whichever of its
// directories that is. Files are hashed, never stored. More than limit
// uncommitted paths are a TooManyDirtyPathsError, found before any is read.
func (g *Git) WorkingContent(dir string, limit int) (WorkingContent, error) {
	head, err := g.execInDir(dir, "rev-parse", "HEAD")
	if err != nil {
		return WorkingContent{}, err
	}
	wtPath, err := g.execInDir(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return WorkingContent{}, err
	}
	content := WorkingContent{Head: head}
	entries, err := dirtyEntries(wtPath)
	if err != nil || len(entries) == 0 {
		return content, err
	}
	if len(entries) > limit {
		return content, &TooManyDirtyPathsError{Count: len(entries), Limit: limit, Example: entries[len(entries)-1].path}
	}
	var paths []string
	for _, entry := range entries {
		if !slices.Contains(paths, entry.path) {
			paths = append(paths, entry.path)
		}
	}
	index, err := g.IndexVersions(wtPath, paths)
	if err != nil {
		return content, err
	}
	if content.Changes, err = workingVersions(wtPath, paths, index, entries); err != nil {
		return content, err
	}
	for _, path := range paths {
		if index[path] == VersionAbsent && content.Changes[path] != VersionAbsent {
			content.Untracked = append(content.Untracked, path)
		}
	}
	slices.Sort(content.Untracked)
	return content, nil
}

// ContentDifference says how a checkout's content differs from a commit.
type ContentDifference struct {
	// Other lists the paths the commit holds with another version, or that the
	// checkout tracked and the commit lacks.
	Other []string
	// Extra lists the untracked paths that the commit lacks.
	Extra []string
}

// ContentComparison compares checkout contents with one commit. It lists each
// commit it meets once.
type ContentComparison struct {
	git    *Git
	commit string
	trees  map[string]map[string]string
}

func (g *Git) CompareContentWith(commit string) *ContentComparison {
	return &ContentComparison{git: g, commit: commit, trees: map[string]map[string]string{}}
}

func (c *ContentComparison) tree(commit string) (map[string]string, error) {
	if versions, ok := c.trees[commit]; ok {
		return versions, nil
	}
	versions, err := c.git.allTreeVersions(c.git.projectRoot, commit)
	if err != nil {
		return nil, err
	}
	c.trees[commit] = versions
	return versions, nil
}

// Difference returns the paths whose version in content is not the one the
// commit holds.
func (c *ContentComparison) Difference(content WorkingContent) (ContentDifference, error) {
	var difference ContentDifference
	want, err := c.tree(c.commit)
	if err != nil {
		return difference, err
	}
	head, err := c.tree(content.Head)
	if err != nil {
		return difference, err
	}
	got := maps.Clone(head)
	maps.Copy(got, content.Changes)
	maps.DeleteFunc(got, func(_, version string) bool { return version == VersionAbsent })
	for path, version := range got {
		switch _, wanted := want[path]; {
		case wanted && version == want[path]:
		case !wanted && slices.Contains(content.Untracked, path):
			difference.Extra = append(difference.Extra, path)
		default:
			difference.Other = append(difference.Other, path)
		}
	}
	for path := range want {
		if _, held := got[path]; !held {
			difference.Other = append(difference.Other, path)
		}
	}
	slices.Sort(difference.Extra)
	slices.Sort(difference.Other)
	return difference, nil
}

// String names the content for a person: the commit and the number of
// uncommitted paths.
func (c WorkingContent) String() string {
	if c.Head == "" {
		return "unknown content"
	}
	const shortLength = 9
	head := c.Head[:min(shortLength, len(c.Head))]
	if len(c.Changes) == 0 {
		return head
	}
	return fmt.Sprintf("%s with %d uncommitted paths", head, len(c.Changes))
}

// Identity is equal for two contents that hold the same versions.
func (c WorkingContent) Identity() string {
	var identity strings.Builder
	identity.WriteString(c.Head)
	for _, path := range slices.Sorted(maps.Keys(c.Changes)) {
		fmt.Fprintf(&identity, "\x00%s\x00%s\x00%v", path, c.Changes[path], slices.Contains(c.Untracked, path))
	}
	return identity.String()
}
