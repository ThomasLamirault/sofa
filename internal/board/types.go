package board

import (
	"errors"
	"math"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

var (
	ErrInvalidInput = errors.New("invalid input")
	ErrNotFound     = errors.New("not found")
	ErrArchived     = errors.New("ticket is archived")
)

type Stage string

const (
	StageDraft     Stage = "draft"
	StageDesign    Stage = "design"
	StageImplement Stage = "implement"
	StageTest      Stage = "test"
	StageDeploy    Stage = "deploy"
	StageDone      Stage = "done"
)

func (s Stage) Valid() bool {
	switch s {
	case StageDraft, StageDesign, StageImplement, StageTest, StageDeploy, StageDone:
		return true
	default:
		return false
	}
}

func NextStage(from Stage) (Stage, bool) {
	switch from {
	case StageDesign:
		return StageImplement, true
	case StageImplement:
		return StageTest, true
	case StageTest:
		return StageDeploy, true
	case StageDeploy:
		return StageDone, true
	default:
		return "", false
	}
}

func IsGateableStage(s Stage) bool {
	_, ok := NextStage(s)
	return ok
}

type Priority string

const (
	PriorityHigh   Priority = "high"
	PriorityMedium Priority = "medium"
	PriorityLow    Priority = "low"
)

func (p Priority) Valid() bool {
	switch p {
	case PriorityHigh, PriorityMedium, PriorityLow:
		return true
	default:
		return false
	}
}

type CreateTicketInput struct {
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Priority    Priority `json:"priority"`
	Tags        []string `json:"tags"`
	ProjectID   *string  `json:"project_id"`
	Repository  string   `json:"repository"`
}

type UpdateTicketInput struct {
	Title        *string   `json:"title"`
	Description  *string   `json:"description"`
	Priority     *Priority `json:"priority"`
	Tags         *[]string `json:"tags"`
	ProjectID    *string   `json:"project_id"`
	ClearProject bool      `json:"clear_project"`
	Repository   *string   `json:"repository"`
}

func (in *UpdateTicketInput) NormalizeAndValidate() error {
	if in.Title != nil {
		trimmed := strings.TrimSpace(*in.Title)
		if trimmed == "" {
			return ErrInvalidInput
		}
		*in.Title = trimmed
	}
	if in.Priority != nil && !in.Priority.Valid() {
		return ErrInvalidInput
	}
	if in.Tags != nil {
		norm := normalizeTags(*in.Tags)
		*in.Tags = norm
	}
	if in.Repository != nil {
		trimmed := strings.TrimSpace(*in.Repository)
		*in.Repository = trimmed
	}
	return nil
}

func (in *CreateTicketInput) NormalizeAndValidate() error {
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" {
		return ErrInvalidInput
	}
	if in.Priority == "" {
		in.Priority = PriorityMedium
	}
	if !in.Priority.Valid() {
		return ErrInvalidInput
	}
	in.Tags = normalizeTags(in.Tags)
	in.Repository = strings.TrimSpace(in.Repository)
	return nil
}

func normalizeTags(tags []string) []string {
	if len(tags) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(tags))
	out := make([]string, 0, len(tags))
	for _, raw := range tags {
		tag := strings.TrimSpace(raw)
		if tag == "" {
			continue
		}
		if _, dup := seen[tag]; dup {
			continue
		}
		seen[tag] = struct{}{}
		out = append(out, tag)
	}
	return out
}

type ExecutionStatus string

const (
	StatusIdle         ExecutionStatus = "idle"
	StatusQueued       ExecutionStatus = "queued"
	StatusRunning      ExecutionStatus = "running"
	StatusWaitingInput ExecutionStatus = "waiting_input"
	StatusReady        ExecutionStatus = "ready"
	StatusFailed       ExecutionStatus = "failed"
	StatusCancelled    ExecutionStatus = "cancelled"
)

type BoardFilter struct {
	ProjectID  string
	Repository string
	Tag        string
	Priority   Priority
	Status     ExecutionStatus
}

type Board struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Columns   []Column  `json:"columns"`
	CreatedAt time.Time `json:"created_at"`
}

type Column struct {
	ID               string   `json:"id"`
	BoardID          string   `json:"board_id"`
	Stage            Stage    `json:"stage"`
	Name             string   `json:"name"`
	Position         int      `json:"position"`
	AgentProfileID   *string  `json:"agent_profile_id,omitempty"`
	AgentProfileName string   `json:"agent_profile_name,omitempty"`
	StagePrompt      string   `json:"stage_prompt"`
	MaxConcurrency   int      `json:"max_concurrency"`
	TimeoutSeconds   int      `json:"timeout_seconds"`
	Tickets          []Ticket `json:"tickets"`
}

type UpdateColumnInput struct {
	AgentProfileID *string `json:"agent_profile_id"`
	ClearProfile   bool    `json:"clear_profile"`
	StagePrompt    *string `json:"stage_prompt"`
	MaxConcurrency *int    `json:"max_concurrency"`
	TimeoutSeconds *int    `json:"timeout_seconds"`
}

type AgentProfile struct {
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	RunnerType       string    `json:"runner_type"`
	Provider         string    `json:"provider"`
	Model            string    `json:"model"`
	BaseURL          string    `json:"base_url"`
	APIKeySecretName string    `json:"api_key_secret_name"`
	ThinkingLevel    string    `json:"thinking_level"`
	TokenBudget      int       `json:"token_budget"`
	SystemPrompt     string    `json:"system_prompt"`
	SelectedSkills   []string  `json:"selected_skills"`
	AllowedSecrets   []string  `json:"allowed_secrets"`
	DeployTargetID   *string   `json:"deploy_target_id,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

type AgentProfileInput struct {
	Name             string   `json:"name"`
	RunnerType       string   `json:"runner_type"`
	Provider         string   `json:"provider"`
	Model            string   `json:"model"`
	BaseURL          string   `json:"base_url"`
	APIKeySecretName string   `json:"api_key_secret_name"`
	ThinkingLevel    string   `json:"thinking_level"`
	TokenBudget      int      `json:"token_budget"`
	SystemPrompt     string   `json:"system_prompt"`
	SelectedSkills   []string `json:"selected_skills"`
	AllowedSecrets   []string `json:"allowed_secrets"`
}

func (in *AgentProfileInput) NormalizeAndValidate() error {
	in.Name = strings.TrimSpace(in.Name)
	in.Provider = strings.TrimSpace(in.Provider)
	in.Model = strings.TrimSpace(in.Model)
	in.RunnerType = strings.TrimSpace(in.RunnerType)
	if in.RunnerType == "" {
		in.RunnerType = "pi"
	}
	if in.Name == "" || in.Provider == "" || in.Model == "" || in.TokenBudget < 0 {
		return ErrInvalidInput
	}
	in.SelectedSkills = normalizeTags(in.SelectedSkills)
	in.AllowedSecrets = normalizeTags(in.AllowedSecrets)
	return nil
}

type UpdateAgentProfileInput struct {
	Name             *string   `json:"name"`
	RunnerType       *string   `json:"runner_type"`
	Provider         *string   `json:"provider"`
	Model            *string   `json:"model"`
	BaseURL          *string   `json:"base_url"`
	APIKeySecretName *string   `json:"api_key_secret_name"`
	ThinkingLevel    *string   `json:"thinking_level"`
	TokenBudget      *int      `json:"token_budget"`
	SystemPrompt     *string   `json:"system_prompt"`
	SelectedSkills   *[]string `json:"selected_skills"`
	AllowedSecrets   *[]string `json:"allowed_secrets"`
}

type DeployTargetType string

const (
	DeployTargetSSH        DeployTargetType = "ssh"
	DeployTargetLightsail  DeployTargetType = "lightsail"
	DeployTargetDockerHost DeployTargetType = "docker-host"
	DeployTargetCustom     DeployTargetType = "custom"
)

func (t DeployTargetType) Valid() bool {
	switch t {
	case DeployTargetSSH, DeployTargetLightsail, DeployTargetDockerHost, DeployTargetCustom:
		return true
	default:
		return false
	}
}

type DeployTarget struct {
	ID                  string           `json:"id"`
	Name                string           `json:"name"`
	TargetType          DeployTargetType `json:"target_type"`
	Config              map[string]any   `json:"config"`
	Instructions        string           `json:"instructions"`
	RequireConfirmation bool             `json:"require_confirmation"`
	AllowedSecrets      []string         `json:"allowed_secrets"`
	DefaultRepository   string           `json:"default_repository"`
	CreatedAt           time.Time        `json:"created_at"`
	UpdatedAt           time.Time        `json:"updated_at"`
}

type DeployTargetInput struct {
	Name                string           `json:"name"`
	TargetType          DeployTargetType `json:"target_type"`
	Config              map[string]any   `json:"config"`
	Instructions        string           `json:"instructions"`
	RequireConfirmation *bool            `json:"require_confirmation"`
	AllowedSecrets      []string         `json:"allowed_secrets"`
	DefaultRepository   string           `json:"default_repository"`
}

func (in *DeployTargetInput) NormalizeAndValidate() error {
	in.Name = strings.TrimSpace(in.Name)
	in.TargetType = DeployTargetType(strings.TrimSpace(string(in.TargetType)))
	if !in.TargetType.Valid() || in.Name == "" {
		return ErrInvalidInput
	}
	if in.Config == nil {
		in.Config = map[string]any{}
	}
	if err := ValidateDeploymentConfig(in.Config); err != nil {
		return err
	}
	in.AllowedSecrets = normalizeTags(in.AllowedSecrets)
	in.DefaultRepository = strings.TrimSpace(in.DefaultRepository)
	return nil
}

type UpdateDeployTargetInput struct {
	Name                *string           `json:"name"`
	TargetType          *DeployTargetType `json:"target_type"`
	Config              *map[string]any   `json:"config"`
	Instructions        *string           `json:"instructions"`
	RequireConfirmation *bool             `json:"require_confirmation"`
	AllowedSecrets      *[]string         `json:"allowed_secrets"`
	DefaultRepository   *string           `json:"default_repository"`
}

type AppSettings struct {
	RepositoriesRoot string `json:"repositories_root"`
}

type TransitionGateMode string

const (
	GateModeHuman        TransitionGateMode = "human"
	GateModeLaya         TransitionGateMode = "laya"
	GateModeAgentProfile TransitionGateMode = "agent_profile"
)

func (m TransitionGateMode) Valid() bool {
	switch m {
	case GateModeHuman, GateModeLaya, GateModeAgentProfile:
		return true
	default:
		return false
	}
}

type GateVerdict string

const (
	VerdictAdvance  GateVerdict = "advance"
	VerdictReject   GateVerdict = "reject"
	VerdictEscalate GateVerdict = "escalate"
)

const (
	DefaultGateConfidenceThreshold = 0.75
	DefaultMaxAutoRejects          = 3
)

type TransitionGate struct {
	Mode                TransitionGateMode `json:"mode"`
	AgentProfileID      *string            `json:"agent_profile_id,omitempty"`
	DeployTargetID      *string            `json:"deploy_target_id,omitempty"`
	FallbackStage       Stage              `json:"fallback_stage"`
	ConfidenceThreshold float64            `json:"confidence_threshold"`
	Criteria            string             `json:"criteria"`
}

func NormalizeTransitionGates(in map[Stage]TransitionGate) (map[Stage]TransitionGate, error) {
	out := make(map[Stage]TransitionGate)
	for st, g := range in {
		if !IsGateableStage(st) {
			return nil, ErrInvalidInput
		}
		if g.Mode == "" {
			g.Mode = GateModeHuman
		}
		if !g.Mode.Valid() {
			return nil, ErrInvalidInput
		}
		if g.FallbackStage == "" {
			g.FallbackStage = StageDraft
		}
		if !g.FallbackStage.Valid() || g.FallbackStage == StageDone {
			return nil, ErrInvalidInput
		}
		if g.ConfidenceThreshold <= 0 {
			g.ConfidenceThreshold = DefaultGateConfidenceThreshold
		}
		if g.ConfidenceThreshold > 1 {
			return nil, ErrInvalidInput
		}
		g.Criteria = strings.TrimSpace(g.Criteria)
		if g.DeployTargetID != nil {
			trimmed := strings.TrimSpace(*g.DeployTargetID)
			if trimmed == "" {
				g.DeployTargetID = nil
			} else {
				g.DeployTargetID = &trimmed
			}
		}
		if g.Mode != GateModeAgentProfile {
			g.AgentProfileID = nil
		} else if g.AgentProfileID == nil || strings.TrimSpace(*g.AgentProfileID) == "" {
			return nil, ErrInvalidInput
		} else {
			trimmed := strings.TrimSpace(*g.AgentProfileID)
			g.AgentProfileID = &trimmed
		}
		if st != StageTest || g.DeployTargetID == nil || strings.TrimSpace(*g.DeployTargetID) == "" {
			g.DeployTargetID = nil
		} else {
			trimmed := strings.TrimSpace(*g.DeployTargetID)
			g.DeployTargetID = &trimmed
		}
		out[st] = g
	}
	return out, nil
}

type GateDecision struct {
	ID         string             `json:"id"`
	TicketID   string             `json:"ticket_id"`
	StageRunID *string            `json:"stage_run_id,omitempty"`
	FromStage  Stage              `json:"from_stage"`
	ToStage    Stage              `json:"to_stage"`
	Engine     TransitionGateMode `json:"engine"`
	Verdict    GateVerdict        `json:"verdict"`
	Confidence float64            `json:"confidence"`
	Reason     string             `json:"reason"`
	CreatedAt  time.Time          `json:"created_at"`
}

type ProjectDeploymentConfig struct {
	TargetType          DeployTargetType `json:"target_type"`
	Config              map[string]any   `json:"config"`
	Instructions        string           `json:"instructions"`
	RequireConfirmation *bool            `json:"require_confirmation"`
	AllowedSecrets      []string         `json:"allowed_secrets"`
}

func (c *ProjectDeploymentConfig) NormalizeAndValidate() error {
	if c == nil {
		return nil
	}
	if !c.TargetType.Valid() {
		return ErrInvalidInput
	}
	if c.Config == nil {
		c.Config = map[string]any{}
	}
	if err := ValidateDeploymentConfig(c.Config); err != nil {
		return err
	}
	c.Instructions = strings.TrimSpace(c.Instructions)
	c.AllowedSecrets = normalizeTags(c.AllowedSecrets)
	if c.RequireConfirmation == nil {
		required := true
		c.RequireConfirmation = &required
	}
	return nil
}

// ValidateDeploymentConfig only accepts structured connection fields and a small set
// of non-secret metadata fields. This intentionally rejects arbitrary string fields:
// they otherwise provide a free-form route for credentials into storage and prompts.
func ValidateDeploymentConfig(config map[string]any) error {
	for key, value := range config {
		if isSecretConfigKey(key) {
			return ErrInvalidInput
		}
		if err := validateDeploymentConfigField(key, value); err != nil {
			return err
		}
	}
	return nil
}

func validDeployPath(path string) bool {
	for _, segment := range strings.Split(path, "/") {
		if looksLikeHighEntropyPathSegment(segment) {
			return false
		}
	}
	return true
}

// looksLikeHighEntropyPathSegment rejects long, high-entropy path components without
// requiring mixed case, but only when the token has digits (and enough digit/upper
// share) so human-readable long names are accepted. Hyphens, underscores, and dots are ignored while scanning
// so token fragments separated by common path-name punctuation are checked together.
func looksLikeHighEntropyPathSegment(segment string) bool {
	var candidate strings.Builder
	checkCandidate := func() bool {
		token := candidate.String()
		candidate.Reset()
		if len(token) < 15 {
			return false
		}
		if hasShortRepeatingPattern(token) {
			return true
		}

		var lowerCount, upperCount, digitCount int
		counts := make(map[rune]int)
		for _, r := range token {
			switch {
			case r >= 'a' && r <= 'z':
				lowerCount++
			case r >= 'A' && r <= 'Z':
				upperCount++
			case r >= '0' && r <= '9':
				digitCount++
			}
			counts[r]++
		}
		if digitCount == 0 {
			return false
		}
		entropy := 0.0
		length := float64(len(token))
		for _, count := range counts {
			p := float64(count) / length
			entropy -= p * math.Log2(p)
		}
		if entropy < 3.5 {
			return false
		}
		if lowerCount > 0 && upperCount > 0 {
			return float64(upperCount)/length >= 0.20 && float64(digitCount)/length >= 0.16
		}
		return float64(digitCount)/length >= 0.25
	}

	for _, r := range segment {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			candidate.WriteRune(r)
		case r == '-' || r == '_' || r == '.':
			// These separators commonly split a single token in path components.
		default:
			if checkCandidate() {
				return true
			}
		}
	}
	return checkCandidate()
}

func hasShortRepeatingPattern(value string) bool {
	runes := []rune(value)
	if len(runes) < 15 {
		return false
	}
	for period := 1; period <= 4; period++ {
		repeats := true
		for i := period; i < len(runes); i++ {
			if runes[i] != runes[i%period] {
				repeats = false
				break
			}
		}
		if repeats {
			return true
		}
	}
	return false
}

func validateDeploymentConfigField(key string, value any) error {
	field := connectionConfigField(key)
	if field != "" {
		if text, ok := value.(string); ok && looksLikeEmbeddedSecret(text) {
			return ErrInvalidInput
		}
		if !validConnectionConfigField(field, value) {
			return ErrInvalidInput
		}
		return nil
	}

	words := splitKeyWords(key)
	name := strings.Join(words, "_")
	switch name {
	case "author", "auth_method", "secret_name":
		text, ok := value.(string)
		if !ok || looksLikeEmbeddedSecret(text) || !validSimpleConfigString(text) {
			return ErrInvalidInput
		}
		return nil
	case "max_tokens":
		if !validConfigInteger(value, 0, 1_000_000) {
			return ErrInvalidInput
		}
		return nil
	}

	// Permit containers only when all their leaves are independently validated.
	// Scalar values under unrecognized keys are never accepted.
	switch nested := value.(type) {
	case map[string]any:
		return ValidateDeploymentConfig(nested)
	case []any:
		for _, item := range nested {
			if itemMap, ok := item.(map[string]any); ok {
				if err := ValidateDeploymentConfig(itemMap); err != nil {
					return err
				}
				continue
			}
			return ErrInvalidInput
		}
	case []string:
		return ErrInvalidInput
	default:
		return ErrInvalidInput
	}
	return nil
}

func connectionConfigField(key string) string {
	words := splitKeyWords(key)
	if len(words) == 0 {
		return ""
	}
	last := words[len(words)-1]
	switch last {
	case "host", "hostname", "server", "user", "username", "path", "region", "endpoint", "address", "port":
		return last
	default:
		return ""
	}
}

func validConnectionConfigField(field string, value any) bool {
	switch field {
	case "port":
		if text, ok := value.(string); ok {
			return validPort(text)
		}
		return validConfigInteger(value, 1, 65535)
	case "user", "username":
		text, ok := value.(string)
		return ok && validUsername(text)
	case "path":
		text, ok := value.(string)
		return ok && validConfigPath(text) && validDeployPath(text)
	case "region":
		text, ok := value.(string)
		return ok && validRegion(text)
	case "endpoint":
		text, ok := value.(string)
		return ok && validEndpoint(text)
	case "host", "hostname", "server", "address":
		text, ok := value.(string)
		return ok && validHost(text)
	default:
		return false
	}
}

func validPort(value string) bool {
	if value == "" {
		return false
	}
	for i := 0; i < len(value); i++ {
		if !isASCIIDigit(value[i]) {
			return false
		}
	}
	port, err := strconv.Atoi(value)
	return err == nil && port > 0 && port <= 65535
}

func validConfigInteger(value any, min, max int64) bool {
	var n int64
	switch number := value.(type) {
	case int:
		n = int64(number)
	case int32:
		n = int64(number)
	case int64:
		n = number
	case float64:
		if number != float64(int64(number)) {
			return false
		}
		n = int64(number)
	default:
		return false
	}
	return n >= min && n <= max
}

func validUsername(value string) bool {
	if value == "" || len(value) > 64 || !isASCIIAlpha(value[0]) && value[0] != '_' {
		return false
	}
	for i := 1; i < len(value); i++ {
		c := value[i]
		if !isASCIIAlpha(c) && !isASCIIDigit(c) && c != '_' && c != '-' && c != '.' {
			return false
		}
	}
	return true
}

func validRegion(value string) bool {
	if value == "" || len(value) > 128 || !isASCIIDigit(value[0]) && !isASCIIAlpha(value[0]) {
		return false
	}
	last := value[len(value)-1]
	if !isASCIIAlpha(last) && !isASCIIDigit(last) {
		return false
	}
	for i := 1; i < len(value)-1; i++ {
		c := value[i]
		if !isASCIIAlpha(c) && !isASCIIDigit(c) && c != '-' {
			return false
		}
	}
	return true
}

func validSimpleConfigString(value string) bool {
	if value == "" || len(value) > 256 || !isASCIIAlpha(value[0]) && !isASCIIDigit(value[0]) {
		return false
	}
	for i := 1; i < len(value); i++ {
		c := value[i]
		if !isASCIIAlpha(c) && !isASCIIDigit(c) && c != '_' && c != '-' && c != '.' && c != ':' && c != '/' {
			return false
		}
	}
	return true
}

func validConfigPath(value string) bool {
	if value == "" || len(value) > 1024 || strings.Contains(value, "..") {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if !isASCIIAlpha(c) && !isASCIIDigit(c) && c != '/' && c != '_' && c != '-' && c != '.' && c != '~' {
			return false
		}
	}
	return true
}

func validEndpoint(value string) bool {
	if validHost(value) {
		return true
	}
	parsed, err := url.Parse(value)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Opaque != "" {
		return false
	}
	path := parsed.EscapedPath()
	return parsed.Host != "" && validHost(parsed.Host) && (path == "" || validConfigPath(path))
}

func validHost(value string) bool {
	if value == "" || strings.TrimSpace(value) != value {
		return false
	}
	if net.ParseIP(value) != nil || len(value) > 2 && value[0] == '[' && value[len(value)-1] == ']' && net.ParseIP(value[1:len(value)-1]) != nil {
		return true
	}
	host := value
	if parsedHost, port, err := net.SplitHostPort(value); err == nil {
		if !validPort(port) {
			return false
		}
		host = parsedHost
	}
	if net.ParseIP(host) != nil {
		return true
	}
	if len(host) == 0 || len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || !isASCIIAlpha(label[0]) && !isASCIIDigit(label[0]) || !isASCIIAlpha(label[len(label)-1]) && !isASCIIDigit(label[len(label)-1]) {
			return false
		}
		for i := 1; i < len(label)-1; i++ {
			c := label[i]
			if !isASCIIAlpha(c) && !isASCIIDigit(c) && c != '-' {
				return false
			}
		}
	}
	return true
}

func isASCIIAlpha(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func isASCIIDigit(c byte) bool { return c >= '0' && c <= '9' }

func isSecretConfigKey(key string) bool {
	words := splitKeyWords(key)
	if len(words) == 0 {
		return false
	}
	joined := strings.Join(words, "_")
	switch joined {
	case "password", "passwd", "pwd", "passphrase", "pass",
		"secret", "token", "bearer", "authorization",
		"credential", "credentials", "apikey", "api_key",
		"privatekey", "private_key", "sshkey", "ssh_key",
		"accesskey", "access_key", "secretkey", "secret_key",
		"clientsecret", "client_secret", "signingsecret", "signing_secret",
		"authtoken", "auth_token", "accesstoken", "access_token",
		"refreshtoken", "refresh_token", "idtoken", "id_token",
		"sessiontoken", "session_token", "apitoken", "api_token",
		"bearertoken", "bearer_token":
		return true
	}

	last := words[len(words)-1]
	switch last {
	case "password", "passwd", "pwd", "passphrase", "secret", "token", "bearer", "credential", "credentials", "authorization":
		return true
	case "pass":
		return len(words) >= 2
	case "key":
		if len(words) >= 2 {
			switch words[len(words)-2] {
			case "api", "private", "ssh", "access", "secret", "signing", "auth", "master", "encryption":
				return true
			}
		}
	}
	return false
}

func splitKeyWords(key string) []string {
	var words []string
	var cur []rune
	runes := []rune(strings.TrimSpace(key))
	flush := func() {
		if len(cur) > 0 {
			words = append(words, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	for i, r := range runes {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			continue
		}
		if i > 0 && unicode.IsUpper(r) && len(cur) > 0 {
			prev := runes[i-1]
			nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
				flush()
			}
		}
		cur = append(cur, r)
	}
	flush()
	return words
}

func looksLikeAWSAccessKeyID(value string) bool {
	if len(value) != 20 {
		return false
	}
	var prefix [4]byte
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		}
		if (c < 'A' || c > 'Z') && (c < '0' || c > '9') {
			return false
		}
		if i < len(prefix) {
			prefix[i] = c
		}
	}
	return string(prefix[:]) == "AKIA" || string(prefix[:]) == "ASIA"
}

func looksLikeHighEntropyToken(value string) bool {
	if len(value) < 32 {
		return false
	}
	counts := make(map[rune]int)
	for _, char := range value {
		// Restrict this fallback heuristic to token-like strings; punctuation
		// used by hostnames and paths should not make them look like credentials.
		if !((char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') ||
			(char >= '0' && char <= '9') || strings.ContainsRune("_-+=", char)) {
			return false
		}
		counts[char]++
	}
	length := float64(len(value))
	entropy := 0.0
	for _, count := range counts {
		probability := float64(count) / length
		entropy -= probability * math.Log2(probability)
	}
	return entropy >= 4.0
}

func looksLikeEmbeddedSecret(value string) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	if strings.Contains(lower, "-----begin ") {
		return true
	}
	for _, prefix := range []string{"ghp_", "gho_", "ghs_", "ghu_", "github_pat_", "xoxb-", "xoxp-", "xoxa-", "xoxs-", "sk-", "aiza", "ya29."} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	if looksLikeAWSAccessKeyID(trimmed) || looksLikeHighEntropyToken(trimmed) {
		return true
	}
	if strings.HasPrefix(lower, "bearer ") || strings.Contains(lower, "password=") || strings.Contains(lower, "token=") {
		return true
	}
	if parsed, err := url.Parse(trimmed); err == nil && parsed.Scheme != "" && parsed.User != nil {
		if _, hasPass := parsed.User.Password(); hasPass {
			return true
		}
	}
	return false
}

type Project struct {
	ID                    string                   `json:"id"`
	Name                  string                   `json:"name"`
	Description           string                   `json:"description"`
	Repository            string                   `json:"repository"`
	DefaultDeployTargetID *string                  `json:"default_deploy_target_id,omitempty"`
	DeploymentConfig      *ProjectDeploymentConfig `json:"deployment_config,omitempty"`
	VariableNames         []string                 `json:"variable_names"`
	TransitionGates       map[Stage]TransitionGate `json:"transition_gates"`
	CreatedAt             time.Time                `json:"created_at"`
	UpdatedAt             time.Time                `json:"updated_at"`
}

type ProjectInput struct {
	Name             string                   `json:"name"`
	Description      string                   `json:"description"`
	Repository       string                   `json:"repository"`
	DeploymentConfig *ProjectDeploymentConfig `json:"deployment_config"`
	TransitionGates  map[Stage]TransitionGate `json:"transition_gates"`
}

func (in *ProjectInput) NormalizeAndValidate() error {
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	in.Repository = strings.TrimSpace(in.Repository)
	if in.Name == "" {
		return ErrInvalidInput
	}
	if err := in.DeploymentConfig.NormalizeAndValidate(); err != nil {
		return err
	}
	normGates, err := NormalizeTransitionGates(in.TransitionGates)
	if err != nil {
		return err
	}
	in.TransitionGates = normGates
	return nil
}

type UpdateProjectInput struct {
	Name             *string                   `json:"name"`
	Description      *string                   `json:"description"`
	Repository       *string                   `json:"repository"`
	DeploymentConfig *ProjectDeploymentConfig  `json:"deployment_config"`
	ClearDeployment  bool                      `json:"clear_deployment"`
	TransitionGates  *map[Stage]TransitionGate `json:"transition_gates"`
}

func SanitizeEnvName(name string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(name) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

type FunctionalCheck struct {
	Requirement string `json:"requirement"`
	Passed      bool   `json:"passed"`
	Notes       string `json:"notes,omitempty"`
}

type TestMetrics struct {
	TestsPassed      int               `json:"tests_passed"`
	TestsFailed      int               `json:"tests_failed"`
	CodeCoveragePct  float64           `json:"code_coverage_pct"`
	FunctionalPassed int               `json:"functional_passed"`
	FunctionalTotal  int               `json:"functional_total"`
	FunctionalChecks []FunctionalCheck `json:"functional_checks,omitempty"`
}

func (m *TestMetrics) Normalize() {
	if len(m.FunctionalChecks) > 0 && m.FunctionalTotal == 0 {
		m.FunctionalTotal = len(m.FunctionalChecks)
		passed := 0
		for _, fc := range m.FunctionalChecks {
			if fc.Passed {
				passed++
			}
		}
		m.FunctionalPassed = passed
	}
}

type Artifact struct {
	ID         string    `json:"id"`
	TicketID   string    `json:"ticket_id"`
	StageRunID string    `json:"stage_run_id"`
	Stage      Stage     `json:"stage"`
	Kind       string    `json:"kind"`
	FilePath   string    `json:"file_path"`
	Content    string    `json:"content"`
	CreatedAt  time.Time `json:"created_at"`
}

type Ticket struct {
	ID              string          `json:"id"`
	BoardID         string          `json:"board_id"`
	ColumnID        string          `json:"column_id"`
	Stage           Stage           `json:"stage"`
	Title           string          `json:"title"`
	Description     string          `json:"description"`
	Priority        Priority        `json:"priority"`
	Tags            []string        `json:"tags"`
	ProjectID       *string         `json:"project_id,omitempty"`
	ProjectName     string          `json:"project_name,omitempty"`
	Repository      string          `json:"repository"`
	DeployTargetID  *string         `json:"deploy_target_id,omitempty"`
	BranchName      string          `json:"branch_name,omitempty"`
	PRURL           string          `json:"pr_url,omitempty"`
	TestMetrics     *TestMetrics    `json:"test_metrics,omitempty"`
	ExecutionStatus ExecutionStatus `json:"execution_status"`
	GateNeedsReview bool            `json:"gate_needs_review"`
	AutoRejectCount int             `json:"auto_reject_count"`
	ColumnEnteredAt time.Time       `json:"column_entered_at"`
	ArchivedAt      *time.Time      `json:"archived_at,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
}

type StageRun struct {
	ID             string          `json:"id"`
	TicketID       string          `json:"ticket_id"`
	Stage          Stage           `json:"stage"`
	AgentProfileID *string         `json:"agent_profile_id,omitempty"`
	SessionID      string          `json:"session_id"`
	Status         ExecutionStatus `json:"status"`
	TokensIn       int             `json:"tokens_in"`
	TokensOut      int             `json:"tokens_out"`
	ErrorMessage   string          `json:"error_message,omitempty"`
	StartedAt      time.Time       `json:"started_at"`
	EndedAt        *time.Time      `json:"ended_at,omitempty"`
}

const (
	TagNeedsReview         = "Needs review"
	TagManagerCancellation = "manager cancellation"
)

type ManagerTrigger string

const (
	ManagerTriggerPeriodic ManagerTrigger = "periodic"
	ManagerTriggerDone     ManagerTrigger = "done"
	ManagerTriggerManual   ManagerTrigger = "manual"
)

type ManagerRunStatus string

const (
	ManagerStatusIdle         ManagerRunStatus = "idle"
	ManagerStatusRunning      ManagerRunStatus = "running"
	ManagerStatusWaitingInput ManagerRunStatus = "waiting_input"
	ManagerStatusReady        ManagerRunStatus = "ready"
	ManagerStatusUnchanged    ManagerRunStatus = "unchanged"
	ManagerStatusFailed       ManagerRunStatus = "failed"
	ManagerStatusCancelled    ManagerRunStatus = "cancelled"
)

type ProposalKind string

const (
	ProposalKindArchiveTicket ProposalKind = "archive_ticket"
	ProposalKindNeedsReview   ProposalKind = "needs_review"
	ProposalKindOrphanCleanup ProposalKind = "orphan_cleanup"
)

func (k ProposalKind) Valid() bool {
	switch k {
	case ProposalKindArchiveTicket, ProposalKindNeedsReview, ProposalKindOrphanCleanup:
		return true
	default:
		return false
	}
}

type ProposalStatus string

const (
	ProposalStatusPending   ProposalStatus = "pending"
	ProposalStatusApproved  ProposalStatus = "approved"
	ProposalStatusDismissed ProposalStatus = "dismissed"
)

func (s ProposalStatus) Valid() bool {
	switch s {
	case ProposalStatusPending, ProposalStatusApproved, ProposalStatusDismissed:
		return true
	default:
		return false
	}
}

type FactoryManagerConfig struct {
	Enabled          bool       `json:"enabled"`
	AgentProfileID   *string    `json:"agent_profile_id,omitempty"`
	AgentProfileName string     `json:"agent_profile_name,omitempty"`
	IntervalSeconds  int        `json:"interval_seconds"`
	CheckOnDone      bool       `json:"check_on_done"`
	SystemPrompt     string     `json:"system_prompt"`
	LastStateHash    string     `json:"last_state_hash,omitempty"`
	LastCheckedAt    *time.Time `json:"last_checked_at,omitempty"`
	NextCheckAt      *time.Time `json:"next_check_at,omitempty"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

type UpdateFactoryManagerConfigInput struct {
	Enabled         *bool   `json:"enabled"`
	AgentProfileID  *string `json:"agent_profile_id"`
	ClearProfile    bool    `json:"clear_profile"`
	IntervalSeconds *int    `json:"interval_seconds"`
	CheckOnDone     *bool   `json:"check_on_done"`
	SystemPrompt    *string `json:"system_prompt"`
}

func (in *UpdateFactoryManagerConfigInput) NormalizeAndValidate() error {
	if in.IntervalSeconds != nil && *in.IntervalSeconds < 0 {
		return ErrInvalidInput
	}
	if in.AgentProfileID != nil {
		trimmed := strings.TrimSpace(*in.AgentProfileID)
		if trimmed == "" {
			in.AgentProfileID = nil
			in.ClearProfile = true
		} else {
			in.AgentProfileID = &trimmed
		}
	}
	return nil
}

type ManagerRun struct {
	ID              string           `json:"id"`
	Trigger         ManagerTrigger   `json:"trigger"`
	TriggerTicketID *string          `json:"trigger_ticket_id,omitempty"`
	Status          ManagerRunStatus `json:"status"`
	StateHash       string           `json:"state_hash,omitempty"`
	Summary         string           `json:"summary"`
	AuditReport     string           `json:"audit_report,omitempty"`
	TokensIn        int              `json:"tokens_in"`
	TokensOut       int              `json:"tokens_out"`
	ErrorMessage    string           `json:"error_message,omitempty"`
	StartedAt       time.Time        `json:"started_at"`
	FinishedAt      *time.Time       `json:"finished_at,omitempty"`
}

type ManagerProposal struct {
	ID           string         `json:"id"`
	ManagerRunID *string        `json:"manager_run_id,omitempty"`
	Kind         ProposalKind   `json:"kind"`
	Status       ProposalStatus `json:"status"`
	Fingerprint  string         `json:"fingerprint"`
	Title        string         `json:"title"`
	Reason       string         `json:"reason"`
	TicketID     *string        `json:"ticket_id,omitempty"`
	TicketTitle  string         `json:"ticket_title,omitempty"`
	TicketStage  Stage          `json:"ticket_stage,omitempty"`
	ProjectID    *string        `json:"project_id,omitempty"`
	ProjectName  string         `json:"project_name,omitempty"`
	Repository   string         `json:"repository,omitempty"`
	BranchName   string         `json:"branch_name,omitempty"`
	WorktreePath string         `json:"worktree_path,omitempty"`
	WorkflowID   string         `json:"workflow_id,omitempty"`
	Metadata     map[string]any `json:"metadata,omitempty"`
	CreatedAt    time.Time      `json:"created_at"`
	ResolvedAt   *time.Time     `json:"resolved_at,omitempty"`
}

type CreateManagerProposalInput struct {
	ManagerRunID *string        `json:"manager_run_id"`
	Kind         ProposalKind   `json:"kind"`
	Fingerprint  string         `json:"fingerprint"`
	Title        string         `json:"title"`
	Reason       string         `json:"reason"`
	TicketID     *string        `json:"ticket_id"`
	ProjectID    *string        `json:"project_id"`
	Repository   string         `json:"repository"`
	BranchName   string         `json:"branch_name"`
	WorktreePath string         `json:"worktree_path"`
	WorkflowID   string         `json:"workflow_id"`
	Metadata     map[string]any `json:"metadata"`
}

func (in *CreateManagerProposalInput) NormalizeAndValidate() error {
	if !in.Kind.Valid() {
		return ErrInvalidInput
	}
	in.Title = strings.TrimSpace(in.Title)
	in.Reason = strings.TrimSpace(in.Reason)
	in.Fingerprint = strings.TrimSpace(in.Fingerprint)
	in.Repository = strings.TrimSpace(in.Repository)
	in.BranchName = strings.TrimSpace(in.BranchName)
	in.WorktreePath = strings.TrimSpace(in.WorktreePath)
	in.WorkflowID = strings.TrimSpace(in.WorkflowID)
	if in.Title == "" {
		return ErrInvalidInput
	}
	if in.Kind == ProposalKindArchiveTicket || in.Kind == ProposalKindNeedsReview {
		if in.TicketID == nil || strings.TrimSpace(*in.TicketID) == "" {
			return ErrInvalidInput
		}
	}
	if in.Kind == ProposalKindOrphanCleanup {
		if in.BranchName == "" && in.WorktreePath == "" && in.WorkflowID == "" {
			return ErrInvalidInput
		}
	}
	return nil
}

type FactoryManagerState struct {
	Config       FactoryManagerConfig `json:"config"`
	Status       ManagerRunStatus     `json:"status"`
	ActiveRunID  string               `json:"active_run_id,omitempty"`
	PendingCheck bool                 `json:"pending_check"`
	Runs         []ManagerRun         `json:"runs"`
	Proposals    []ManagerProposal    `json:"proposals"`
}
