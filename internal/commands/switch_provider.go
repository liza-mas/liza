package commands

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/liza-mas/liza/internal/agentlaunch"
	"github.com/liza-mas/liza/internal/atomicfile"
	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/db"
	lizalog "github.com/liza-mas/liza/internal/log"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/ops"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/rolemodels"
	"github.com/liza-mas/liza/internal/roles"
	"github.com/liza-mas/liza/internal/secretmask"
)

// Who and what a switch is logged as in log.yaml.
const (
	switchProviderLogActor  = "operator"
	switchProviderLogAction = "provider_switched"
)

// ProviderPreflight checks that an agent of role could work on entry's provider
// from this host. This package cannot import the agent runtime that knows how,
// so the CLI passes it in.
type ProviderPreflight func(role string, entry rolemodels.Entry) error

// SwitchProviderOptions names the models.yaml entry to change and its new value.
type SwitchProviderOptions struct {
	ProjectRoot string
	// Target is a pipeline role, or doer or reviewer for the role type's default.
	Target string
	// Item is the 1-based item of an entry list; 0 for a single entry.
	Item      int
	CLI       string
	Model     string
	Reason    string
	Preflight ProviderPreflight
}

// SwitchProviderResult is what a switch changed.
type SwitchProviderResult struct {
	Target  string           `json:"target"`
	Changed bool             `json:"changed"`
	From    rolemodels.Entry `json:"from"`
	To      rolemodels.Entry `json:"to"`
	// Roles are the roles that launch with the changed entry.
	Roles []string `json:"roles"`
	// OwnEntry are the roles of a switched default that keep their own entry.
	OwnEntry []string `json:"own_entry,omitempty"`
	// Warnings are failures after the switch took effect.
	Warnings []string `json:"warnings,omitempty"`
}

// providerSwitch is one switch-provider call.
type providerSwitch struct {
	opts      SwitchProviderOptions
	entry     rolemodels.Entry
	target    rolemodels.Target
	config    models.Config
	roleTypes map[string]string
	reviewers []string
	modelPath string
	// publishFile writes models.yaml; a field so a test can make it fail.
	publishFile func(path string, data []byte) error
}

// SwitchProvider changes the provider one models.yaml entry selects, once the
// new one passed its preflight on this host. A refused switch changes nothing.
func SwitchProvider(opts SwitchProviderOptions) (*SwitchProviderResult, error) {
	s, err := newProviderSwitch(opts)
	if err != nil {
		return nil, err
	}
	from, _, file, err := s.edit()
	if err != nil {
		return nil, err
	}
	result := s.result(from, file)
	if from == s.entry {
		return result, nil
	}
	// The preflight can take minutes, so it holds no lock.
	if err := opts.Preflight(s.preflightRole(result.Roles), s.entry); err != nil {
		return nil, fmt.Errorf("%s keeps its provider: %w", s.target, err)
	}
	preflightedAt := watchNow().UTC()
	err = withProviderSwitchLock(opts.ProjectRoot, func() error {
		return s.publish(from, preflightedAt, result)
	})
	if err != nil {
		return nil, err
	}
	result.Changed = true
	if err := s.log(from); err != nil {
		result.Warnings = append(result.Warnings, fmt.Sprintf("the switch is made but not logged: %v", err))
	}
	return result, nil
}

func newProviderSwitch(opts SwitchProviderOptions) (*providerSwitch, error) {
	if strings.TrimSpace(opts.Reason) == "" {
		return nil, fmt.Errorf("a reason is required")
	}
	state, err := db.For(paths.New(opts.ProjectRoot).StatePath()).ReadSnapshot()
	if err != nil {
		return nil, fmt.Errorf("failed to read state: %w", err)
	}
	pr, err := ops.LoadResolverForModels(opts.ProjectRoot)
	if err != nil {
		return nil, fmt.Errorf("failed to load pipeline resolver: %w", err)
	}
	s := &providerSwitch{
		opts: opts, config: state.Config,
		entry:     rolemodels.Entry{CLI: strings.TrimSpace(opts.CLI), Model: strings.TrimSpace(opts.Model)},
		target:    rolemodels.Target{Item: opts.Item},
		roleTypes: agentlaunch.RoleTypesOf(pr),
		reviewers: reviewerRoles(pr),
		modelPath: paths.New(opts.ProjectRoot).ModelsPath(), publishFile: atomicfile.Write,
	}
	switch _, isRole := s.roleTypes[opts.Target]; {
	case isRole:
		s.target.Role = opts.Target
	case opts.Target == string(roles.RoleTypeDoer), opts.Target == string(roles.RoleTypeReviewer):
		s.target.Type = roles.RoleType(opts.Target)
	default:
		return nil, fmt.Errorf("unknown role %q (must be doer, reviewer or one of %s)", opts.Target, strings.Join(s.roleNames(), ", "))
	}
	return s, nil
}

func (s *providerSwitch) roleNames() []string {
	names := make([]string, 0, len(s.roleTypes))
	for role := range s.roleTypes {
		names = append(names, role)
	}
	slices.Sort(names)
	return names
}

// edit returns the target's present entry, the file's content with the new one
// and that content decoded, validated as every agent start validates it.
func (s *providerSwitch) edit() (from rolemodels.Entry, content []byte, file rolemodels.File, err error) {
	data, err := os.ReadFile(s.modelPath)
	if err != nil && !os.IsNotExist(err) {
		return from, nil, file, err
	}
	before, err := rolemodels.Parse(data)
	if err != nil {
		return from, nil, file, fmt.Errorf("%s: %w", s.modelPath, err)
	}
	if _, own := before.Roles[s.target.Role]; s.target.Role != "" && !own {
		if _, list := before.ReviewSlots(s.target.Role); list && slices.Contains(s.reviewers, s.target.Role) {
			// Its own single entry would silently replace the whole list.
			return from, nil, file, fmt.Errorf("%s takes its entry list from defaults.%s: switch an item there (%s), or give the role its own list in %s first",
				s.target.Role, roles.RoleTypeReviewer, brand.Command(switchProviderCommandName, string(roles.RoleTypeReviewer), switchFlagItem, "<n>"), paths.ModelsFileName)
		}
	}
	if from, err = s.target.Entry(before); err != nil {
		return from, nil, file, err
	}
	if content, err = rolemodels.SetEntry(data, s.target, s.entry); err != nil {
		return from, nil, file, fmt.Errorf("%s: %w", s.modelPath, err)
	}
	if file, err = rolemodels.Parse(content); err != nil {
		return from, nil, file, err
	}
	return from, content, file, agentlaunch.ValidateRoleModels(file, s.roleTypes, s.config)
}

// result names the roles the edited file makes run the new entry.
func (s *providerSwitch) result(from rolemodels.Entry, file rolemodels.File) *SwitchProviderResult {
	result := &SwitchProviderResult{Target: s.target.String(), From: from, To: s.entry, Roles: []string{}}
	if s.target.Role != "" {
		result.Roles = append(result.Roles, s.target.Role)
		return result
	}
	for _, role := range s.roleNames() {
		// defaults.doer covers orchestrators too.
		if (s.roleTypes[role] == string(roles.RoleTypeReviewer)) != (s.target.Type == roles.RoleTypeReviewer) {
			continue
		}
		if _, own := file.Roles[role]; own {
			result.OwnEntry = append(result.OwnEntry, role)
			continue
		}
		result.Roles = append(result.Roles, role)
	}
	return result
}

// preflightRole is the role the preflight launches as: one the switch concerns.
func (s *providerSwitch) preflightRole(affected []string) string {
	if len(affected) > 0 {
		return affected[0]
	}
	return string(s.target.Type)
}

// publish makes the switch, under the record lock. It writes the pending switch
// first, then models.yaml, then the finished record.
func (s *providerSwitch) publish(from rolemodels.Entry, preflightedAt time.Time, result *SwitchProviderResult) error {
	now := watchNow().UTC()
	present, content, file, err := s.edit()
	if err != nil {
		return err
	}
	if present != from {
		return fmt.Errorf("%s changed from %s to %s during the preflight; nothing was switched, run the command again", s.target, DescribeEntry(from), DescribeEntry(present))
	}
	// Other entries may have changed during the preflight: name the roles anew.
	*result = *s.result(from, file)
	// Settles an interrupted switch, and dates an earlier edit before this one.
	_, record, _, err := currentSwitchRecord(s.opts.ProjectRoot, s.reviewers, now)
	if err != nil {
		return err
	}
	record.announce(file, s.entry, now, preflightedAt)
	if err := record.write(s.opts.ProjectRoot); err != nil {
		return fmt.Errorf("record the switch: %w", err)
	}
	if err := s.publishFile(s.modelPath, content); err != nil {
		record.dropPending()
		if undoErr := record.write(s.opts.ProjectRoot); undoErr != nil {
			return fmt.Errorf("nothing was switched: %w (the pending record stays and is dropped at the next check: %v)", err, undoErr)
		}
		return fmt.Errorf("nothing was switched: %w", err)
	}
	// From here the switch is made. The pending record alone is enough for the
	// next holder of the lock to finish it.
	if err := record.reconciled(file, s.reviewers, now, now).write(s.opts.ProjectRoot); err != nil {
		result.Warnings = append(result.Warnings, fmt.Sprintf("the switch is made; its record is completed at the next check: %v", err))
	}
	return nil
}

// announce adds the pending switch to every selection that models.yaml, once
// written as file, gives the new entry.
func (r *providerSwitchRecord) announce(file rolemodels.File, entry rolemodels.Entry, now, preflightedAt time.Time) {
	for i := range r.Selections {
		selection := &r.Selections[i]
		selection.Pending = nil
		entries, _ := reviewerEntries(file, selection.Role)
		if at := max(selection.Item-1, 0); at < len(entries) && entries[at] == entry && selection.Current.entry() != entry {
			selection.Pending = &pendingSwitch{CLI: entry.CLI, Model: entry.Model, Since: now, PreflightedAt: preflightedAt}
		}
	}
}

func (r *providerSwitchRecord) dropPending() {
	for i := range r.Selections {
		r.Selections[i].Pending = nil
	}
}

func (s *providerSwitch) log(from rolemodels.Entry) error {
	return lizalog.New(paths.New(s.opts.ProjectRoot).LogPath()).Append(lizalog.Entry{
		Agent:  switchProviderLogActor,
		Action: switchProviderLogAction,
		Detail: fmt.Sprintf("%s: %s -> %s; reason: %s", s.target, DescribeEntry(from), DescribeEntry(s.entry), secretmask.New().MaskText(strings.TrimSpace(s.opts.Reason))),
	})
}

// DescribeEntry names a models.yaml entry in messages; the zero Entry is a role the
// file does not cover.
func DescribeEntry(entry rolemodels.Entry) string {
	switch {
	case entry.CLI == "":
		return "the default CLI"
	case entry.Model != "":
		return entry.CLI + " (" + entry.Model + ")"
	}
	return entry.CLI
}

// Spellings of the command the messages of this package name.
const (
	switchProviderCommandName = "switch-provider"
	switchFlagItem            = "--item"
	switchFlagModel           = "--model"
	switchFlagReason          = "--reason"
)

// otherCLI stands for the provider the operator chooses.
var otherCLI = rolemodels.Entry{CLI: "<other-cli>"}

// switchProviderCommand is the command that gives target (at item) entry.
func switchProviderCommand(target string, item int, entry rolemodels.Entry) string {
	args := []string{switchProviderCommandName, target}
	if item > 0 {
		args = append(args, switchFlagItem, strconv.Itoa(item))
	}
	args = append(args, agentFlagCLI, entry.CLI)
	if entry.Model != "" {
		args = append(args, switchFlagModel, entry.Model)
	}
	return brand.Command(append(args, switchFlagReason, "<why>")...)
}
