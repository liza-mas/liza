package statevalidate

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
)

// ArtifactRef is a normalized, repo-relative artifact path with its state owner.
type ArtifactRef struct {
	Path  string
	Raw   string
	Owner ArtifactRefOwner
}

// ArtifactRefOwner identifies the state field that owns an artifact reference.
type ArtifactRefOwner struct {
	Field       string
	TaskID      string
	OutputIndex *int
}

// CollectArtifactRefs returns every protected artifact ref in deterministic
// order, normalized to repo-relative paths with fragments stripped.
func CollectArtifactRefs(state *models.State, projectRoot string) ([]ArtifactRef, error) {
	return collectArtifactRefs(state, projectRoot, func(task models.Task) bool {
		return task.Status == models.TaskStatusMerged
	})
}

// CollectMergeArtifactRefs returns refs protected by a merge candidate. Output
// refs from unrelated in-flight tasks are excluded because their artifacts may
// exist only in their own worktrees until those tasks merge.
func CollectMergeArtifactRefs(state *models.State, projectRoot, mergingTaskID string) ([]ArtifactRef, error) {
	return collectArtifactRefs(state, projectRoot, func(task models.Task) bool {
		return task.Status == models.TaskStatusMerged || task.ID == mergingTaskID
	})
}

func collectArtifactRefs(state *models.State, projectRoot string, includeOutputRefs func(models.Task) bool) ([]ArtifactRef, error) {
	if state == nil {
		return nil, fmt.Errorf("state is nil")
	}

	collector := artifactRefCollector{projectRoot: projectRoot}
	if err := collector.add("goal.spec_ref", state.Goal.SpecRef, "", nil); err != nil {
		return nil, err
	}
	for _, task := range state.Tasks {
		if artifactRefsRetired(task) {
			continue
		}
		if err := collector.add("spec_ref", task.SpecRef, task.ID, nil); err != nil {
			return nil, err
		}
		if err := collector.add("epic_ref", task.EpicRef, task.ID, nil); err != nil {
			return nil, err
		}
		if err := collector.add("plan_ref", task.PlanRef, task.ID, nil); err != nil {
			return nil, err
		}
		if err := collector.add("arch_ref", task.ArchRef, task.ID, nil); err != nil {
			return nil, err
		}
		if !includeOutputRefs(task) {
			continue
		}
		for i, entry := range task.Output {
			outputIndex := i
			outputRefs := []struct {
				field string
				value string
			}{
				{field: "spec_ref", value: entry.SpecRef},
				{field: "epic_ref", value: entry.EpicRef},
				{field: "plan_ref", value: entry.PlanRef},
				{field: "arch_ref", value: entry.ArchRef},
			}
			for _, ref := range outputRefs {
				field := fmt.Sprintf("output[%d].%s", i, ref.field)
				if err := collector.add(field, ref.value, task.ID, &outputIndex); err != nil {
					return nil, err
				}
			}
		}
	}

	sort.Slice(collector.refs, func(i, j int) bool {
		return artifactRefLess(collector.refs[i], collector.refs[j])
	})
	return collector.refs, nil
}

type artifactRefCollector struct {
	projectRoot string
	refs        []ArtifactRef
}

func (c *artifactRefCollector) add(field, raw, taskID string, outputIndex *int) error {
	if raw == "" {
		return nil
	}
	owner := ArtifactRefOwner{
		Field:       field,
		TaskID:      taskID,
		OutputIndex: cloneInt(outputIndex),
	}
	path, err := normalizeArtifactRefPath(raw, c.projectRoot)
	if err != nil {
		return &ArtifactRefError{
			Field:       owner.Field,
			Value:       raw,
			TaskID:      owner.TaskID,
			OutputIndex: cloneInt(owner.OutputIndex),
			Cause:       err.cause,
		}
	}
	c.refs = append(c.refs, ArtifactRef{
		Path:  path,
		Raw:   raw,
		Owner: owner,
	})
	return nil
}

// RepoRelativeArtifactRef returns ref as the clean path of a file relative to
// projectRoot, its #fragment kept byte for byte, or an *ArtifactRefError when
// the path leaves the project. Creation stores this form because pinned lookup
// reads <revision>:<path>, which only a repository-relative path can satisfy.
func RepoRelativeArtifactRef(projectRoot, field, ref, taskID string) (string, error) {
	if ref == "" {
		return "", nil
	}
	refFile := paths.SplitRefFile(ref)
	path, err := repoRelativeArtifactPath(projectRoot, refFile)
	if err == nil && paths.SplitRefFile(path) != path {
		// A resolved link led to a name holding "#": the ref would be cut there.
		err = &artifactRefNormalizeError{cause: artifactRefInvalidPathSyntaxCause}
	}
	if err != nil {
		return "", &ArtifactRefError{Field: field, Value: ref, TaskID: taskID, Cause: err.cause}
	}
	return path + ref[len(refFile):], nil
}

// repoRelativeArtifactPath maps a task worktree path to the project file of the
// same name. Only a prefix at the project root is one: the marker deeper down
// is another project's. The mapped path is located in turn, as a link there may
// lead elsewhere, but mapped only once: a link back into a worktree would never
// settle. A path still in a worktree has no project form and keeps its prefix,
// which task validation refuses.
func repoRelativeArtifactPath(projectRoot, refFile string) (string, *artifactRefNormalizeError) {
	path, err := locateArtifactPath(projectRoot, refFile)
	if err != nil || !strings.HasPrefix(path, paths.WorktreesDirName+"/") {
		return path, err
	}
	return locateArtifactPath(projectRoot, paths.NormalizeSpecRef(path))
}

// locateArtifactPath compares the ref with the project after resolving the
// symlinks above the file, so an aliased project root still matches and a
// linked directory cannot lead outside. The file itself stays unresolved: the
// existence check refuses a symlinked artifact.
func locateArtifactPath(projectRoot, refFile string) (string, *artifactRefNormalizeError) {
	absRoot, err := filepath.Abs(projectRoot)
	if err != nil {
		return "", &artifactRefNormalizeError{cause: artifactRefAbsoluteOutsideRepoCause}
	}
	absRef, outside := refFile, artifactRefAbsoluteOutsideRepoCause
	if !paths.IsAbsAnyPlatform(refFile) {
		cleaned, err := normalizeRelativeArtifactRefPath(refFile)
		if err != nil {
			return "", err
		}
		absRef, outside = filepath.Join(absRoot, filepath.FromSlash(cleaned)), artifactRefPathTraversalCause
	}
	path, refErr := normalizeAbsoluteArtifactRefPath(
		filepath.Join(resolveExistingAncestors(filepath.Dir(absRef)), filepath.Base(absRef)), resolveExistingAncestors(absRoot))
	if refErr != nil {
		if refErr.cause == artifactRefAbsoluteOutsideRepoCause {
			refErr.cause = outside
		}
		return "", refErr
	}
	// Another platform's absolute path joined to the root looks relative.
	if paths.IsAbsAnyPlatform(path) {
		return "", &artifactRefNormalizeError{cause: artifactRefAbsoluteOutsideRepoCause}
	}
	return path, nil
}

// resolveExistingAncestors resolves the symlinks of the part of dir that exists
// on disk; a file present only on the integration branch may lack its directory.
func resolveExistingAncestors(dir string) string {
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		return resolved
	}
	parent := filepath.Dir(dir)
	if parent == dir {
		return dir
	}
	return filepath.Join(resolveExistingAncestors(parent), filepath.Base(dir))
}

type artifactRefNormalizeError struct {
	cause string
}

func normalizeArtifactRefPath(raw, projectRoot string) (string, *artifactRefNormalizeError) {
	if cause := validateArtifactRefSyntax(raw); cause != "" {
		return "", &artifactRefNormalizeError{cause: cause}
	}
	refFile := paths.SplitRefFile(raw)
	if isAbsAnyPlatform(refFile) {
		return normalizeAbsoluteArtifactRefPath(refFile, projectRoot)
	}
	return normalizeRelativeArtifactRefPath(refFile)
}

func normalizeRelativeArtifactRefPath(refFile string) (string, *artifactRefNormalizeError) {
	cleaned := filepath.Clean(refFile)
	if cleaned == "." || cleaned == "" {
		return "", &artifactRefNormalizeError{cause: artifactRefEmptyPathCause}
	}
	if pathEscapesRepo(cleaned) {
		return "", &artifactRefNormalizeError{cause: artifactRefPathTraversalCause}
	}
	return filepath.ToSlash(cleaned), nil
}

func normalizeAbsoluteArtifactRefPath(refFile, projectRoot string) (string, *artifactRefNormalizeError) {
	if !filepath.IsAbs(refFile) {
		return "", &artifactRefNormalizeError{cause: artifactRefAbsoluteOutsideRepoCause}
	}
	absRoot, err := filepath.Abs(projectRoot)
	if err != nil {
		return "", &artifactRefNormalizeError{cause: artifactRefAbsoluteOutsideRepoCause}
	}
	absRef, err := filepath.Abs(refFile)
	if err != nil {
		return "", &artifactRefNormalizeError{cause: artifactRefAbsoluteOutsideRepoCause}
	}
	rel, err := filepath.Rel(absRoot, absRef)
	if err != nil {
		return "", &artifactRefNormalizeError{cause: artifactRefAbsoluteOutsideRepoCause}
	}
	if rel == "." || rel == "" {
		return "", &artifactRefNormalizeError{cause: artifactRefEmptyPathCause}
	}
	if pathEscapesRepo(rel) {
		return "", &artifactRefNormalizeError{cause: artifactRefAbsoluteOutsideRepoCause}
	}
	return filepath.ToSlash(filepath.Clean(rel)), nil
}

func pathEscapesRepo(path string) bool {
	return path == ".." || strings.HasPrefix(path, ".."+string(filepath.Separator)) || strings.HasPrefix(filepath.ToSlash(path), "../")
}

func artifactRefLess(left, right ArtifactRef) bool {
	if left.Path != right.Path {
		return left.Path < right.Path
	}
	if left.Owner.TaskID != right.Owner.TaskID {
		return left.Owner.TaskID < right.Owner.TaskID
	}
	leftIndex, leftHasIndex := outputIndexSortValue(left.Owner.OutputIndex)
	rightIndex, rightHasIndex := outputIndexSortValue(right.Owner.OutputIndex)
	if leftHasIndex != rightHasIndex {
		return !leftHasIndex
	}
	if leftIndex != rightIndex {
		return leftIndex < rightIndex
	}
	if left.Owner.Field != right.Owner.Field {
		return left.Owner.Field < right.Owner.Field
	}
	return left.Raw < right.Raw
}

func outputIndexSortValue(index *int) (int, bool) {
	if index == nil {
		return 0, false
	}
	return *index, true
}

func cloneInt(value *int) *int {
	if value == nil {
		return nil
	}
	cloned := *value
	return &cloned
}

// driveLetterPrefixLen is the length of a Windows drive prefix such as "C:".
const driveLetterPrefixLen = 2

func isAbsAnyPlatform(path string) bool {
	if filepath.IsAbs(path) {
		return true
	}
	if len(path) >= driveLetterPrefixLen && path[1] == ':' {
		c := path[0]
		return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
	}
	return false
}
