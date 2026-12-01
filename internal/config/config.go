// Package config — 配置加载（docs/design.md §13）：Loop × Harness × Model 绑定表
// 活在 flywheel.config.json，不在 skill 里，不硬编码。默认值表与 Node 版
// CONFIG_DEFAULTS 逐字一致；字段缺省由 Normalize 回填。
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/ckanner/flywheel/internal/decision"
	"github.com/ckanner/flywheel/templates"
)

// LoopBinding 非 execute 角色的绑定（loops 表）。
type LoopBinding struct {
	NativeProfile   string `json:"native-profile,omitempty"`
	Harness         string `json:"harness"`
	Model           string `json:"model"`
	Channel         string `json:"channel"`
	Provider        string `json:"provider,omitempty"`
	Thinking        string `json:"thinking"`
	ResidentSession bool   `json:"resident-session"`
	// Presence preserves an explicit Plan opt-out through profile expansion.
	ResidentSessionSet bool `json:"-"`
}

// RouteBinding execute 角色按 packet.route 的绑定（routes 表）。
type RouteBinding struct {
	NativeProfile string `json:"native-profile,omitempty"`
	Harness       string `json:"harness"`
	Model         string `json:"model"`
	Channel       string `json:"channel"`
	Provider      string `json:"provider,omitempty"`
	Thinking      string `json:"thinking"`
}

// Channel 渠道定义：env-key 可为 null（订阅 OAuth 登录，无 key 注入）。
type Channel struct {
	EnvKey          *string           `json:"env-key"`
	Fallback        string            `json:"fallback"`
	Harness         string            `json:"harness"`
	Provider        string            `json:"provider,omitempty"`
	Models          map[string]string `json:"models"`
	CacheHitRateMin *float64          `json:"cache-hit-rate-min"`
}

// ModelProfile is a reusable model binding. Session policy belongs to its loop.
type ModelProfile struct {
	NativeProfile string `json:"native-profile,omitempty"`
	Harness       string `json:"harness"`
	Model         string `json:"model"`
	Channel       string `json:"channel"`
	Provider      string `json:"provider,omitempty"`
	Thinking      string `json:"thinking,omitempty"`
}

// Price 每百万 token 的美元价（pricing 表）。
type Price struct {
	Input     float64 `json:"input"`
	Output    float64 `json:"output"`
	CacheRead float64 `json:"cache-read"`
}

// BudgetConfig 预算熔断（铁律 9）：enforce off|soft|hard（默认 off）。
type BudgetConfig struct {
	Enforce         string `json:"enforce"`
	DailyTokenLimit *int64 `json:"daily-token-limit"`
}

// GuardrailsConfig bounds loop iterations without dollar/token throttling.
// Healthy strictly-converging loops continue up to ConvergenceFuse; stalled or
// rebounding loops circuit-break immediately.
type GuardrailsConfig struct {
	MaxPacketAttempts *int `json:"max-packet-attempts"`
	MaxReviewRounds   *int `json:"max-review-rounds"`
	MaxTaskCalls      *int `json:"max-task-calls"`
	ConvergenceFuse   *int `json:"convergence-fuse,omitempty"`
	MaxPlanRevisions  *int `json:"max-plan-revisions,omitempty"`
}

// AcceptanceConfig configures Tier 3 final system acceptance and L4 Live/LCU verification.
type AcceptanceConfig struct {
	FinalTier            string   `json:"final-tier,omitempty"` // auto | always | off
	LiveMode             string   `json:"live-mode,omitempty"`  // auto | required | off
	Viewports            []string `json:"viewports,omitempty"`
	ServerReadyTimeoutMs int64    `json:"server-ready-timeout-ms,omitempty"`
}

// DeliveryHandoffConfig configures the interactive DSH delivery handoff session
// launched on explicit human trigger in Stage 4.
type DeliveryHandoffConfig struct {
	Provider        string `json:"provider,omitempty"`
	Model           string `json:"model,omitempty"`
	ReasoningEffort string `json:"reasoning-effort,omitempty"`
	AgentPreset     string `json:"agent-preset,omitempty"`
	PermissionMode  string `json:"permission-mode,omitempty"` // default | workspace-write | danger-full-access | read-only
	AgentTeam       *bool  `json:"agent-team,omitempty"`
}

// DeliveryConfig selects the delivery target, local merge defaults, and DSH handoff session defaults.
type DeliveryConfig struct {
	Endpoint               string                `json:"endpoint,omitempty"`
	LocalMergeStrategy     string                `json:"local-merge-strategy,omitempty"` // squash | merge | ff-only
	MigrateLedgerOnCleanup *bool                 `json:"migrate-ledger-on-cleanup,omitempty"`
	Handoff                DeliveryHandoffConfig `json:"handoff,omitzero"`
}

// WatchdogConfig 双计时看门狗参数（§6）。Roles 只覆盖指定角色的
// idle/wall 上限；规划角色默认允许更长的静默研究，而执行角色保持较短
// 的挂起检测。KillGrace 始终全局，收尾宽限不能按角色缩短。
type WatchdogConfig struct {
	IdleTimeoutMs int64                         `json:"idle-timeout-ms"`
	WallTimeoutMs int64                         `json:"wall-timeout-ms"`
	KillGraceMs   int64                         `json:"kill-grace-ms"`
	Roles         map[string]WatchdogRoleConfig `json:"roles,omitempty"`
}

type WatchdogRoleConfig struct {
	IdleTimeoutMs int64 `json:"idle-timeout-ms,omitempty"`
	WallTimeoutMs int64 `json:"wall-timeout-ms,omitempty"`
}

// RetryConfig 传输层重试（§6）。
type RetryConfig struct {
	BaseDelayMs         float64  `json:"base-delay-ms"`
	MaxDelayMs          float64  `json:"max-delay-ms"`
	Jitter              *float64 `json:"jitter"` // nil=默认 0.1；显式 0=无 jitter（C7）
	MaxTransportRetries int      `json:"max-transport-retries"`
}

// CredentialsConfig live 凭证人工确认轮询（§9）。
type CredentialsConfig struct {
	PollIntervalMs int64 `json:"poll-interval-ms"`
	TimeoutMs      int64 `json:"timeout-ms"`
}

// VerifyConfig 闸门命令参数（§4.4）。
type VerifyConfig struct {
	CommandTimeoutMs      int64    `json:"command-timeout-ms"`
	PrepareCmd            string   `json:"prepare-cmd,omitempty"`
	EnvAllowlist          []string `json:"env-allowlist"`
	TestFilePatterns      []string `json:"test-file-patterns"`
	ProtectedTestPatterns []string `json:"protected-test-patterns"`
}

// DefectInjectionConfig 缺陷注入抽检（§4.3，常备无开关）。
type DefectInjectionConfig struct {
	// EveryNUnits 指针化：区分"未声明"（nil → 默认 5）与"显式 0"（非法，
	// Validate 报错）——review 指出 Normalize 先行会吞掉显式零值。
	EveryNUnits        *int    `json:"every-n-units"`
	TestFileRatioBoost float64 `json:"test-file-ratio-boost"`
	Patch              string  `json:"patch"`
	TestCmd            string  `json:"test-cmd"`
}

// WorktreeConfig 单元级 worktree 隔离开关（v0.16，默认开启）。
type WorktreeConfig struct {
	Enabled *bool `json:"enabled"`
}

// PermissionsConfig selects the host policy independently from stage duties.
// Existing files retain role-based behavior unless they explicitly opt in.
type PermissionsConfig struct {
	Mode     string            `json:"mode"`
	Bindings map[string]string `json:"bindings,omitempty"`
}

// Source intake 任务源（§4.5）：github-issues | command。
type Source struct {
	Name   string   `json:"name"`
	Type   string   `json:"type"`
	Repo   string   `json:"repo"`
	Labels []string `json:"labels"`
	Limit  int      `json:"limit"`
	Cmd    string   `json:"cmd"`
}

// IntakeConfig intake 源表。
type IntakeConfig struct {
	Sources []Source `json:"sources"`
}

// Config 完整配置（缺省值已归一）。
type SchedulerConfig struct {
	Mode        string         `json:"mode"`
	MaxParallel int            `json:"max-parallel"`
	Providers   map[string]int `json:"providers,omitempty"`
	Dispatch    string         `json:"dispatch,omitempty"`
	Prewarm     bool           `json:"prewarm,omitempty"`
}

type Config struct {
	Subscription    *SubscriptionPolicy      `json:"subscription,omitempty"`
	Planning        PlanningConfig           `json:"planning,omitzero"`
	NativeProfiles  map[string]NativeProfile `json:"native-profiles,omitempty"`
	ExecutionPolicy *ExecutionPolicy         `json:"execution-policy,omitempty"`
	JEV             JEVConfig                `json:"jev"`
	Scheduler       SchedulerConfig          `json:"scheduler"`
	Version         *int                     `json:"version"`
	Drivers         map[string]string        `json:"drivers"`
	Loops           map[string]LoopBinding   `json:"loops"`
	Routes          map[string]RouteBinding  `json:"routes"`
	Channels        map[string]Channel       `json:"channels"`
	Profiles        map[string]ModelProfile  `json:"profiles,omitempty"`
	ProfileRefs     map[string]string        `json:"-"`
	Budget          BudgetConfig             `json:"budget"`
	Guardrails      GuardrailsConfig         `json:"guardrails,omitzero"`
	Acceptance      AcceptanceConfig         `json:"acceptance,omitzero"`
	Delivery        DeliveryConfig           `json:"delivery,omitzero"`
	Watchdog        WatchdogConfig           `json:"watchdog"`
	Retry           RetryConfig              `json:"retry"`
	Credentials     CredentialsConfig        `json:"credentials"`
	Verify          VerifyConfig             `json:"verify"`
	DefectInjection DefectInjectionConfig    `json:"defect-injection"`
	Worktree        WorktreeConfig           `json:"worktree"`
	Permissions     PermissionsConfig        `json:"permissions"`
	Sessions        SessionsConfig           `json:"sessions"`
	JudgePanel      *LoopBinding             `json:"judge-panel"` // v0.18 A3：里程碑终验第二意见（nil=关闭）；与 loops.judge 主判异厂商
	Intake          IntakeConfig             `json:"intake"`
	Pricing         map[string]Price         `json:"pricing"`
	MockBehaviors   map[string]any           `json:"mock-behaviors"`
	File            string                   `json:"-"`
}

// Default 返回 §13 法定默认值表（Go 迁移时与 Node CONFIG_DEFAULTS 逐字一致；
// drivers 值后改 mock|real 二值——harness 选择归绑定表，此处只选驱动实现）。
func Default() Config {
	return Config{
		JEV: JEVConfig{
			Model: "jev-1.14.0", KeyEnv: "MEROUTER_API_KEY", TimeoutMS: 10000, MaxCalls: 100,
			MinApplicability: 0.65, MinChoice: 0.55,
			AllowedData: []decision.Category{decision.TaskSummary, decision.DiagnosticFacts, decision.Source},
		},
		Drivers: map[string]string{"plan": "real", "execute": "real", "review": "real"},
		Budget:  BudgetConfig{Enforce: "off", DailyTokenLimit: nil},
		Guardrails: GuardrailsConfig{
			MaxPacketAttempts: new(5),
			MaxReviewRounds:   new(3),
			MaxTaskCalls:      new(500),
			ConvergenceFuse:   new(8),
			MaxPlanRevisions:  new(3),
		},
		Acceptance: AcceptanceConfig{
			FinalTier:            "auto",
			LiveMode:             "auto",
			Viewports:            []string{"1280x800", "840x848", "375x667"},
			ServerReadyTimeoutMs: 15_000,
		},
		Delivery: DeliveryConfig{
			Endpoint:               "local",
			LocalMergeStrategy:     "squash",
			MigrateLedgerOnCleanup: boolPtr(true),
			Handoff: DeliveryHandoffConfig{
				Provider:        "chatgpt",
				Model:           "gpt-6.2-sol",
				ReasoningEffort: "high",
				AgentPreset:     "heavy",
				PermissionMode:  "default",
				AgentTeam:       boolPtr(false),
			},
		},
		Watchdog: WatchdogConfig{
			IdleTimeoutMs: 300_000,
			WallTimeoutMs: 7_200_000,
			KillGraceMs:   5_000,
			// Design and plan calls can legitimately wait for a model or an
			// observed native subagent without stdout activity. Execute and
			// live-verify get a 13-minute idle allowance so providers with an
			// internal 10m0s SSE stream idle timeout (e.g. agy's 10m0s + 4s
			// in-session auto-retry) can recover natively before Flywheel's
			// external watchdog terminates the process group, while review
			// keeps tighter hang detection.
			Roles: map[string]WatchdogRoleConfig{
				"design-plan":   {IdleTimeoutMs: 1_200_000},
				"design-review": {IdleTimeoutMs: 1_200_000},
				"plan":          {IdleTimeoutMs: 1_200_000},
				"plan-review":   {IdleTimeoutMs: 1_200_000},
				"execute":       {IdleTimeoutMs: 780_000},
				"live-verify":   {IdleTimeoutMs: 780_000},
			},
		},
		Retry: RetryConfig{
			BaseDelayMs:         500,
			MaxDelayMs:          10_000,
			Jitter:              new(0.1),
			MaxTransportRetries: 5,
		},
		DefectInjection: DefectInjectionConfig{EveryNUnits: new(5), TestFileRatioBoost: 0.5},
		Verify:          VerifyConfig{CommandTimeoutMs: 300_000},
		Worktree:        WorktreeConfig{Enabled: boolPtr(true)},
		Permissions:     PermissionsConfig{Mode: "role-based"},
		Scheduler:       SchedulerConfig{Mode: "parallel", MaxParallel: 3, Dispatch: "ready-queue"},
		Sessions:        SessionsConfig{Mode: "scoped", PolicyVersion: SessionPolicyVersion, Context: "verified-incremental"},
		Credentials:     CredentialsConfig{PollIntervalMs: 30_000, TimeoutMs: 86_400_000},
	}
}

func boolPtr(b bool) *bool { return &b }

// Normalize 将缺省字段回填为默认值（Node deepMerge 语义的零值等价）。
func (c *Config) Normalize() {
	d := Default()
	c.JEV.normalize()
	if c.Scheduler.Mode == "" {
		c.Scheduler.Mode = "serial"
	}
	if c.Scheduler.MaxParallel == 0 {
		c.Scheduler.MaxParallel = d.Scheduler.MaxParallel
	}
	if c.Scheduler.Dispatch == "" {
		c.Scheduler.Dispatch = d.Scheduler.Dispatch
	}
	if c.Sessions.Mode == "" && c.Sessions.PolicyVersion == 0 && c.Sessions.Roles == nil && c.Sessions.Quality == (SessionQualityPolicy{}) && c.Sessions.Context == "" {
		c.Sessions = d.Sessions
	}
	if c.Permissions.Mode == "" {
		c.Permissions.Mode = d.Permissions.Mode
	}
	if c.Drivers == nil {
		c.Drivers = d.Drivers
	}
	if c.Budget.Enforce == "" {
		c.Budget.Enforce = "off"
	}
	if c.Guardrails.MaxPacketAttempts == nil {
		c.Guardrails.MaxPacketAttempts = new(5)
	}
	if c.Guardrails.MaxReviewRounds == nil {
		c.Guardrails.MaxReviewRounds = new(3)
	}
	if c.Guardrails.MaxTaskCalls == nil {
		c.Guardrails.MaxTaskCalls = new(500)
	}
	if c.Guardrails.ConvergenceFuse == nil {
		c.Guardrails.ConvergenceFuse = new(8)
	}
	if c.Guardrails.MaxPlanRevisions == nil {
		c.Guardrails.MaxPlanRevisions = new(3)
	}
	if c.Acceptance.FinalTier == "" {
		c.Acceptance.FinalTier = d.Acceptance.FinalTier
	}
	if c.Acceptance.LiveMode == "" {
		c.Acceptance.LiveMode = d.Acceptance.LiveMode
	}
	if len(c.Acceptance.Viewports) == 0 {
		c.Acceptance.Viewports = append([]string{}, d.Acceptance.Viewports...)
	}
	if c.Acceptance.ServerReadyTimeoutMs == 0 {
		c.Acceptance.ServerReadyTimeoutMs = d.Acceptance.ServerReadyTimeoutMs
	}
	if c.Delivery.Endpoint == "" {
		c.Delivery.Endpoint = d.Delivery.Endpoint
	}
	if c.Delivery.LocalMergeStrategy == "" {
		c.Delivery.LocalMergeStrategy = d.Delivery.LocalMergeStrategy
	}
	if c.Delivery.MigrateLedgerOnCleanup == nil {
		c.Delivery.MigrateLedgerOnCleanup = d.Delivery.MigrateLedgerOnCleanup
	}
	if c.Delivery.Handoff.Provider == "" && c.Delivery.Handoff.Model == "" {
		c.Delivery.Handoff.Provider = d.Delivery.Handoff.Provider
		c.Delivery.Handoff.Model = d.Delivery.Handoff.Model
	}
	if c.Delivery.Handoff.ReasoningEffort == "" {
		c.Delivery.Handoff.ReasoningEffort = d.Delivery.Handoff.ReasoningEffort
	}
	if c.Delivery.Handoff.AgentPreset == "" {
		c.Delivery.Handoff.AgentPreset = d.Delivery.Handoff.AgentPreset
	}
	if c.Delivery.Handoff.PermissionMode == "" {
		c.Delivery.Handoff.PermissionMode = d.Delivery.Handoff.PermissionMode
	}
	if c.Delivery.Handoff.AgentTeam == nil {
		c.Delivery.Handoff.AgentTeam = d.Delivery.Handoff.AgentTeam
	}
	if c.Watchdog.IdleTimeoutMs == 0 {
		c.Watchdog.IdleTimeoutMs = d.Watchdog.IdleTimeoutMs
	}
	if c.Watchdog.WallTimeoutMs == 0 {
		c.Watchdog.WallTimeoutMs = d.Watchdog.WallTimeoutMs
	}
	if c.Watchdog.KillGraceMs == 0 {
		c.Watchdog.KillGraceMs = d.Watchdog.KillGraceMs
	}
	if c.Watchdog.Roles == nil {
		c.Watchdog.Roles = d.Watchdog.Roles
	} else {
		roles := make(map[string]WatchdogRoleConfig, len(c.Watchdog.Roles)+len(d.Watchdog.Roles))
		for role, value := range d.Watchdog.Roles {
			roles[role] = value
		}
		for role, value := range c.Watchdog.Roles {
			defaults, known := roles[role]
			if !known {
				roles[role] = value
				continue
			}
			if value.IdleTimeoutMs == 0 {
				value.IdleTimeoutMs = defaults.IdleTimeoutMs
			}
			if value.WallTimeoutMs == 0 {
				value.WallTimeoutMs = defaults.WallTimeoutMs
			}
			roles[role] = value
		}
		c.Watchdog.Roles = roles
	}
	if c.Retry.BaseDelayMs == 0 {
		c.Retry.BaseDelayMs = d.Retry.BaseDelayMs
	}
	if c.Retry.MaxDelayMs == 0 {
		c.Retry.MaxDelayMs = d.Retry.MaxDelayMs
	}
	if c.Retry.Jitter == nil {
		c.Retry.Jitter = d.Retry.Jitter
	}
	if c.Retry.MaxTransportRetries == 0 {
		c.Retry.MaxTransportRetries = d.Retry.MaxTransportRetries
	}
	if c.DefectInjection.EveryNUnits == nil {
		five := 5
		c.DefectInjection.EveryNUnits = &five
	}
	if c.DefectInjection.TestFileRatioBoost == 0 {
		c.DefectInjection.TestFileRatioBoost = d.DefectInjection.TestFileRatioBoost
	}
	if c.Verify.CommandTimeoutMs == 0 {
		c.Verify.CommandTimeoutMs = d.Verify.CommandTimeoutMs
	}
	if c.Credentials.PollIntervalMs == 0 {
		c.Credentials.PollIntervalMs = d.Credentials.PollIntervalMs
	}
	if c.Credentials.TimeoutMs == 0 {
		c.Credentials.TimeoutMs = d.Credentials.TimeoutMs
	}
	if c.Worktree.Enabled == nil {
		c.Worktree.Enabled = d.Worktree.Enabled
	}
}

var watchdogRoles = map[string]bool{
	"plan": true, "execute": true, "review": true, "judge": true, "judge-panel": true,
	"design-plan": true, "design-review": true, "plan-review": true, "investigate": true, "live-verify": true,
}

// validateWatchdog keeps the per-role map machine-checkable. Zero values were
// already normalized from defaults; an explicit negative or unknown role is a
// configuration error rather than a silently ignored override.
func (c *Config) validateWatchdog() error {
	check := func(name string, idle, wall int64) error {
		if idle < 1 || idle > 86_400_000 {
			return fmt.Errorf("watchdog.%s.idle-timeout-ms must be between 1 and 86400000", name)
		}
		if wall < 1 || wall > 86_400_000 {
			return fmt.Errorf("watchdog.%s.wall-timeout-ms must be between 1 and 86400000", name)
		}
		return nil
	}
	if err := check("global", c.Watchdog.IdleTimeoutMs, c.Watchdog.WallTimeoutMs); err != nil {
		return err
	}
	for role, value := range c.Watchdog.Roles {
		if !watchdogRoles[role] {
			return fmt.Errorf("watchdog.roles contains unknown role %q", role)
		}
		if value.IdleTimeoutMs == 0 && value.WallTimeoutMs == 0 {
			return fmt.Errorf("watchdog.roles.%s requires an idle or wall timeout override", role)
		}
		if value.IdleTimeoutMs != 0 {
			if err := check(role, value.IdleTimeoutMs, c.Watchdog.WallTimeoutMs); err != nil {
				return err
			}
		}
		if value.WallTimeoutMs != 0 {
			if err := check(role, c.Watchdog.IdleTimeoutMs, value.WallTimeoutMs); err != nil {
				return err
			}
		}
	}
	return nil
}

var viewportPattern = regexp.MustCompile(`^[1-9][0-9]{2,3}x[1-9][0-9]{2,3}$`)

func (c *Config) validateAcceptance() error {
	switch c.Acceptance.FinalTier {
	case "", "auto", "always", "off":
	default:
		return errors.New("acceptance.final-tier must be auto|always|off")
	}
	switch c.Acceptance.LiveMode {
	case "", "auto", "required", "off":
	default:
		return errors.New("acceptance.live-mode must be auto|required|off")
	}
	for _, vp := range c.Acceptance.Viewports {
		if !viewportPattern.MatchString(vp) {
			return fmt.Errorf("acceptance.viewports contains invalid viewport %q (expected WxH)", vp)
		}
	}
	if c.Acceptance.ServerReadyTimeoutMs < 1000 || c.Acceptance.ServerReadyTimeoutMs > 120_000 {
		return errors.New("acceptance.server-ready-timeout-ms must be between 1000 and 120000")
	}
	return nil
}

func (c *Config) validateDelivery() error {
	switch c.Delivery.Endpoint {
	case "", "local", "draft-pr", "pr-review", "auto-merge":
	default:
		return errors.New("delivery.endpoint must be local|draft-pr|pr-review|auto-merge")
	}
	switch c.Delivery.LocalMergeStrategy {
	case "", "squash", "merge", "ff-only":
	default:
		return errors.New("delivery.local-merge-strategy must be squash|merge|ff-only")
	}
	switch c.Delivery.Handoff.PermissionMode {
	case "", "default", "workspace-write", "danger-full-access", "read-only":
	default:
		return errors.New("delivery.handoff.permission-mode must be default|workspace-write|danger-full-access|read-only")
	}
	switch c.Delivery.Handoff.ReasoningEffort {
	case "", "auto", "low", "medium", "high", "xhigh", "max":
	default:
		return errors.New("delivery.handoff.reasoning-effort must be auto|low|medium|high|xhigh|max")
	}
	return nil
}

// Validate 执行 §5 版本纪律与法定枚举校验（与 Node loadConfig 校验集一致）。
func (c *Config) Validate() error {
	if err := c.validateSubscriptionCLI(); err != nil {
		return err
	}
	if err := c.validateNativeProfiles(); err != nil {
		return err
	}
	var jev any
	_ = json.Unmarshal(configJSON(c.JEV), &jev)
	if err := validateJEV(jev); err != nil {
		return err
	}
	if err := c.JEV.validateTarget(); err != nil {
		return err
	}
	if c.JEV.Enabled && c.JEV.Backend == "subscription" {
		if _, err := c.ResolveJEVSubscription(); err != nil {
			return err
		}
	}
	if c.Scheduler.Mode != "serial" && c.Scheduler.Mode != "parallel" || c.Scheduler.MaxParallel < 1 || c.Scheduler.MaxParallel > 8 {
		return errors.New("scheduler requires serial|parallel and max-parallel between 1 and 8")
	}
	if c.Scheduler.Dispatch != "batch" && c.Scheduler.Dispatch != "ready-queue" {
		return errors.New("scheduler dispatch requires batch|ready-queue")
	}
	for channel, limit := range c.Scheduler.Providers {
		if channel == "" || limit < 1 || limit > 8 {
			return errors.New("scheduler provider limits must be between 1 and 8")
		}
	}

	if err := c.validateWatchdog(); err != nil {
		return err
	}
	if err := c.Sessions.validate(); err != nil {
		return err
	}
	if err := c.validateExecutionPolicy(); err != nil {
		return err
	}
	var permissions any
	_ = json.Unmarshal(configJSON(c.Permissions), &permissions)
	if err := validatePermissions(permissions); err != nil {
		return err
	}
	if c.Version != nil && (*c.Version < 1) {
		return errors.New("version must be a positive integer")
	}
	switch c.Budget.Enforce {
	case "off", "soft", "hard":
	default:
		return errors.New("budget.enforce must be off|soft|hard")
	}
	if c.Budget.DailyTokenLimit != nil && *c.Budget.DailyTokenLimit <= 0 {
		return errors.New("budget.daily-token-limit must be a positive integer or null")
	}
	if c.Guardrails.MaxPacketAttempts != nil && (*c.Guardrails.MaxPacketAttempts < 1 || *c.Guardrails.MaxPacketAttempts > 20) {
		return errors.New("guardrails.max-packet-attempts must be between 1 and 20")
	}
	if c.Guardrails.MaxReviewRounds != nil && (*c.Guardrails.MaxReviewRounds < 1 || *c.Guardrails.MaxReviewRounds > 10) {
		return errors.New("guardrails.max-review-rounds must be between 1 and 10")
	}
	if c.Guardrails.MaxTaskCalls != nil && (*c.Guardrails.MaxTaskCalls < 1 || *c.Guardrails.MaxTaskCalls > 2000) {
		return errors.New("guardrails.max-task-calls must be between 1 and 2000")
	}
	if c.Guardrails.ConvergenceFuse != nil && (*c.Guardrails.ConvergenceFuse < 1 || *c.Guardrails.ConvergenceFuse > 20) {
		return errors.New("guardrails.convergence-fuse must be between 1 and 20")
	}
	if c.Guardrails.MaxPlanRevisions != nil && (*c.Guardrails.MaxPlanRevisions < 1 || *c.Guardrails.MaxPlanRevisions > 10) {
		return errors.New("guardrails.max-plan-revisions must be between 1 and 10")
	}
	if err := c.validateAcceptance(); err != nil {
		return err
	}
	if err := c.validateDelivery(); err != nil {
		return err
	}
	if c.Retry.Jitter != nil && *c.Retry.Jitter < 0 {
		return errors.New("retry.jitter must be >= 0")
	}
	// judge-panel（v0.18 A3）：启用即必须完整声明 model+channel——半配置在
	// 终验时才爆不如加载期 fail-fast。
	if c.JudgePanel != nil {
		if c.JudgePanel.Model == "" || c.JudgePanel.Channel == "" || c.JudgePanel.Harness == "" {
			return errors.New("judge-panel requires harness, model and channel")
		}
	}
	// EveryNUnits 为指针：nil = 未声明（Normalize 回填默认）；显式声明则必须
	// >= 1——显式 0 不再被 Normalize 的默认值吞掉（review 修正）。
	if c.DefectInjection.EveryNUnits != nil && *c.DefectInjection.EveryNUnits < 1 {
		return errors.New("defect-injection.every-n-units must be an integer >= 1")
	}
	if c.Verify.PrepareCmd != "" && (strings.TrimSpace(c.Verify.PrepareCmd) == "" || len(c.Verify.PrepareCmd) > 1000 || strings.ContainsRune(c.Verify.PrepareCmd, 0)) {
		return errors.New("verify.prepare-cmd must be a non-blank command of at most 1000 bytes without NUL")
	}
	for name, patterns := range map[string][]string{
		"test-file-patterns":      c.Verify.TestFilePatterns,
		"protected-test-patterns": c.Verify.ProtectedTestPatterns,
	} {
		for _, pattern := range patterns {
			if _, err := regexp.Compile(pattern); err != nil {
				return fmt.Errorf("verify.%s: %w", name, err)
			}
		}
	}
	validateHarness := func(harness string) error {
		switch harness {
		case "", "pi", "omp", "kimi", "codex", "codex-pro", "claude-code-pro", "antigravity", "zcode", "dsh":
			return nil
		default:
			return fmt.Errorf("unsupported harness %q", harness)
		}
	}
	for name, b := range c.Loops {
		if b.Harness == "antigravity" {
			if err := ValidateAntigravityBinding(b.Model, b.Thinking); err != nil {
				return fmt.Errorf("loops.%s: %w", name, err)
			}
		}
		if err := validateHarness(b.Harness); err != nil {
			return fmt.Errorf("loops.%s: %w", name, err)
		}
		if (b.Harness == "codex-pro" || b.Harness == "claude-code-pro" || b.Harness == "antigravity") && b.ResidentSession {
			return fmt.Errorf("loops.%s: resident-session is unsupported for %s; use sessions.mode for scoped history", name, b.Harness)
		}
		if (b.Harness == "codex-pro" || b.Harness == "claude-code-pro" || b.Harness == "antigravity") && (strings.TrimSpace(b.Model) == "" || strings.TrimSpace(b.Channel) == "") {
			return fmt.Errorf("loops.%s: %s requires explicit model and channel", name, b.Harness)
		}
		if err := c.validateBindingProvider(b.Harness, b.Channel, b.Provider); err != nil {
			return fmt.Errorf("loops.%s: %w", name, err)
		}
	}
	for name, b := range c.Routes {
		if b.Harness == "antigravity" {
			if err := ValidateAntigravityBinding(b.Model, b.Thinking); err != nil {
				return fmt.Errorf("routes.%s: %w", name, err)
			}
		}
		if err := validateHarness(b.Harness); err != nil {
			return fmt.Errorf("routes.%s: %w", name, err)
		}
		if (b.Harness == "codex-pro" || b.Harness == "claude-code-pro" || b.Harness == "antigravity") && (strings.TrimSpace(b.Model) == "" || strings.TrimSpace(b.Channel) == "") {
			return fmt.Errorf("routes.%s: %s requires explicit model and channel", name, b.Harness)
		}
		if err := c.validateBindingProvider(b.Harness, b.Channel, b.Provider); err != nil {
			return fmt.Errorf("routes.%s: %w", name, err)
		}
	}
	for name, b := range c.Channels {
		if err := validateHarness(b.Harness); err != nil {
			return fmt.Errorf("channels.%s: %w", name, err)
		}
		if b.Provider != "" && (b.Harness != "dsh" || strings.TrimSpace(b.Provider) == "") {
			return fmt.Errorf("channels.%s.provider requires harness dsh and a non-blank provider", name)
		}
		if b.Harness == "claude-code-pro" && b.EnvKey != nil && !ClaudeCodeProCredentialAllowed(*b.EnvKey) {
			return fmt.Errorf("channels.%s: claude-code-pro env-key is not supported by its public machine API", name)
		}
	}
	for name, b := range c.Profiles {
		if b.Harness == "antigravity" {
			if err := ValidateAntigravityBinding(b.Model, b.Thinking); err != nil {
				return fmt.Errorf("profiles.%s: %w", name, err)
			}
		}
		if strings.TrimSpace(b.Harness) == "" || strings.TrimSpace(b.Model) == "" || strings.TrimSpace(b.Channel) == "" {
			return fmt.Errorf("profiles.%s requires harness, model and channel", name)
		}
		if err := validateHarness(b.Harness); err != nil {
			return fmt.Errorf("profiles.%s: %w", name, err)
		}
		if err := c.validateBindingProvider(b.Harness, b.Channel, b.Provider); err != nil {
			return fmt.Errorf("profiles.%s: %w", name, err)
		}
	}
	if c.JudgePanel != nil {
		if c.JudgePanel.Harness == "antigravity" {
			if err := ValidateAntigravityBinding(c.JudgePanel.Model, c.JudgePanel.Thinking); err != nil {
				return fmt.Errorf("judge-panel: %w", err)
			}
		}
		if (c.JudgePanel.Harness == "codex-pro" || c.JudgePanel.Harness == "claude-code-pro" || c.JudgePanel.Harness == "antigravity") && c.JudgePanel.ResidentSession {
			return fmt.Errorf("judge-panel: resident-session is unsupported for %s; use sessions.mode for scoped history", c.JudgePanel.Harness)
		}
		if err := c.validateBindingProvider(c.JudgePanel.Harness, c.JudgePanel.Channel, c.JudgePanel.Provider); err != nil {
			return fmt.Errorf("judge-panel: %w", err)
		}
		return validateHarness(c.JudgePanel.Harness)
	}
	return nil
}

// GlobalConfigEnv 全局配置路径覆盖环境变量（测试/多实例用）。
const GlobalConfigEnv = "FLYWHEEL_CONFIG"

// GlobalConfigPath 全局配置路径：env 覆盖 → ~/.config/flywheel/flywheel.config.json。
func GlobalConfigPath() (string, error) {
	if p := os.Getenv(GlobalConfigEnv); p != "" {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "flywheel", "flywheel.config.json"), nil
}

// embeddedTable 注入缝（测试模拟内嵌读取失败）；生产恒 EmbeddedTable。
var embeddedTable = EmbeddedTable

// EmbeddedTable 内嵌的 §13 法定表原文（templates/flywheel.config.example.json
// 经 go:embed 随二进制分发——二进制版本即法定表版本，安装/开发同一份）。
func EmbeddedTable() ([]byte, error) {
	return templates.FS.ReadFile("flywheel.config.example.json")
}

// MaterializeGlobal 把内嵌法定表物化为全局配置文件（已存在则原样保留——
// 用户改过的不覆盖）；返回路径与是否本次新建。安装语义：用户拿到手的就是
// 一个可直接编辑的真实文件。
func MaterializeGlobal() (string, bool, error) {
	path, err := GlobalConfigPath()
	if err != nil {
		return "", false, err
	}
	if _, serr := os.Lstat(path); serr == nil {
		return path, false, nil
	}
	raw, err := embeddedTable()
	if err != nil {
		return "", false, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", false, err
	}
	created, err := materializeGlobalFile(path, raw)
	return path, created, err
}

// Load 读取配置，四级发现链（v0.22 分发定稿）：task 目录 → 工作目录（项目根）
// → 全局（~/.config/flywheel/flywheel.config.json——缺失时从内嵌法定表物化，
// 首次运行即安装出可编辑的全局配置）→ 内嵌法定表（最终兜底：HOME 不可写等
// 边缘下工具仍可用）。项目级与全局的关系：越靠近任务越优先，用户改全局即
// 改默认，项目放文件即覆盖默认。
func Load(taskDir, cwd string) (*Config, error) {
	return load(taskDir, cwd, true)
}

// LoadReadOnly follows the same discovery and validation rules without creating
// a global configuration file. Inspecting configuration never installs anything.
func LoadReadOnly(taskDir, cwd string) (*Config, error) {
	return load(taskDir, cwd, false)
}

func load(taskDir, cwd string, materialize bool) (*Config, error) {
	if file := FindConfigFile(taskDir, cwd); file != "" {
		return loadFile(file)
	}
	if path, gerr := GlobalConfigPath(); gerr == nil {
		if materialize {
			_, _, _ = MaterializeGlobal() // 幂等；失败退内嵌表，不因 HOME 不可写卡死
		}
		if _, serr := os.Lstat(path); serr == nil || (!os.IsNotExist(serr) && !errors.Is(serr, syscall.ENOTDIR)) {
			return loadFile(path)
		}
	}
	raw, err := embeddedTable()
	if err != nil {
		return nil, fmt.Errorf("embedded legal table: %w", err)
	}
	return parseConfig(raw, "(embedded legal table)")
}

func loadFile(file string) (*Config, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	c, err := parseConfig(raw, file)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return c, nil
}

func parseConfig(raw []byte, source string) (*Config, error) {
	expanded, refs, err := expandProfiles(raw)
	if err != nil {
		return nil, err
	}
	var c Config
	decoder := json.NewDecoder(bytes.NewReader(expanded))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&c); err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}
	c.File = source
	c.ProfileRefs = refs
	markResidentSessionPresence(expanded, &c)
	// Normalize（回填缺省）→ Validate。EveryNUnits 指针化后二者可兼得：
	// nil = 未声明 → 回填默认；显式 0 非 nil → Validate 报错（review 修正：
	// 显式零值不再被默认值吞掉）。
	c.Normalize()
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

// FindConfigFile 返回首个存在的候选配置路径（task 目录 → 项目根），无则返回 ""。
func FindConfigFile(taskDir, cwd string) string {
	for _, dir := range []string{taskDir, cwd} {
		if dir == "" {
			continue
		}
		c := filepath.Join(dir, "flywheel.config.json")
		if _, err := os.Lstat(c); err == nil || (!os.IsNotExist(err) && !errors.Is(err, syscall.ENOTDIR)) {
			return c
		}
	}
	return ""
}
