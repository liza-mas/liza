package models

import "time"

// DeepReviewConfig is absent on goals created before the Deep Review stage.
type DeepReviewConfig struct {
	Enabled                 bool  `yaml:"enabled" json:"enabled"`
	GenerationLimit         int   `yaml:"generation_limit,omitempty" json:"generation_limit,omitempty"`
	RepairRoundLimit        int   `yaml:"repair_round_limit,omitempty" json:"repair_round_limit,omitempty"`
	IntegrationRecheckLimit int   `yaml:"integration_recheck_limit,omitempty" json:"integration_recheck_limit,omitempty"`
	TokenLimit              int64 `yaml:"token_limit,omitempty" json:"token_limit,omitempty"`
}

func (config *DeepReviewConfig) IsEnabled() bool {
	return config != nil && config.Enabled
}

func (policy *DeepReviewConfig) WithDefaults() DeepReviewConfig {
	var config DeepReviewConfig
	if policy != nil {
		config = *policy
	}
	if config.GenerationLimit == 0 {
		config.GenerationLimit = 4
	}
	if config.RepairRoundLimit == 0 {
		config.RepairRoundLimit = 2
	}
	if config.IntegrationRecheckLimit == 0 {
		config.IntegrationRecheckLimit = 3
	}
	return config
}

// DeepReviewAssessment records what an independent reviewer found before
// inspecting the analyst's submission. Nil Findings denotes an explicit clean
// assessment, not an absent assessment.
type DeepReviewAssessment struct {
	TaskID       string              `yaml:"task_id" json:"task_id"`
	SourceCommit string              `yaml:"source_commit" json:"source_commit"`
	Reviewer     string              `yaml:"reviewer" json:"reviewer"`
	At           time.Time           `yaml:"at" json:"at"`
	Evidence     string              `yaml:"evidence" json:"evidence"`
	Findings     []DeepReviewFinding `yaml:"findings,omitempty" json:"findings,omitempty"`
}

type DeepReviewFinding struct {
	ID       string `yaml:"id" json:"id"`
	Priority string `yaml:"priority" json:"priority"`
	Evidence string `yaml:"evidence" json:"evidence"`
}

// DeepReviewReconciliation covers one immutable report submission.
type DeepReviewReconciliation struct {
	TaskID       string            `yaml:"task_id" json:"task_id"`
	ReportCommit string            `yaml:"report_commit" json:"report_commit"`
	Reviewer     string            `yaml:"reviewer" json:"reviewer"`
	Evidence     string            `yaml:"evidence" json:"evidence"`
	Withdrawals  map[string]string `yaml:"withdrawals,omitempty" json:"withdrawals,omitempty"`
}

// DeepReviewUsage records cumulative accounting at turn boundaries. A pending
// turn survives a supervisor exit, so a missing settlement is never a zero.
type DeepReviewUsage struct {
	Pending       *DeepReviewTurn `yaml:"pending,omitempty" json:"pending,omitempty"`
	KnownTokens   int64           `yaml:"known_tokens,omitempty" json:"known_tokens,omitempty"`
	UnknownTurns  int             `yaml:"unknown_turns,omitempty" json:"unknown_turns,omitempty"`
	CostUSD       float64         `yaml:"cost_usd,omitempty" json:"cost_usd,omitempty"`
	UnpricedTurns int             `yaml:"unpriced_turns,omitempty" json:"unpriced_turns,omitempty"`
}

type DeepReviewTurn struct {
	ID              string    `yaml:"id" json:"id"`
	TaskID          string    `yaml:"task_id" json:"task_id"`
	AgentID         string    `yaml:"agent_id" json:"agent_id"`
	AgentGeneration string    `yaml:"agent_generation,omitempty" json:"agent_generation,omitempty"`
	Started         time.Time `yaml:"started_at" json:"started_at"`
	Deadline        time.Time `yaml:"deadline" json:"deadline"`
}
