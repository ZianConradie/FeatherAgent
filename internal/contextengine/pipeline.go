package contextengine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/featheragent/featheragent/internal/agent"
	"github.com/featheragent/featheragent/internal/archive"
	"github.com/featheragent/featheragent/internal/tokens"
)

// PipelineConfig configures the Context Engine tool-result pipeline.
// Archive is the session archive used to preserve original captured output
// before any model-facing reduction. Counter is the existing tokenizer used
// for deterministic candidate comparisons.
type PipelineConfig struct {
	Archive *archive.ArchiveSession
	Counter *tokens.Counter
}

// ConfigurePipeline attaches the archive and tokenizer to a Context Engine
// created through New. Existing Context Engine implementations that do not
// implement the pipeline are left unchanged.
func ConfigurePipeline(eng ContextEngine, cfg PipelineConfig) {
	if e, ok := eng.(*engine); ok && e.pipeline != nil {
		e.pipeline.configure(cfg)
	}
}

// InvalidateActiveContext clears model-active result knowledge for an engine.
// Production runtimes call this after compaction so references never point at
// content the model can no longer see.
func InvalidateActiveContext(eng ContextEngine) {
	if e, ok := eng.(*engine); ok && e.pipeline != nil {
		e.pipeline.invalidate()
	}
}

type resultInfo struct {
	seq          int
	toolName     string
	argsSig      string
	outputHash   string
	key          string
	completeBody bool
	active       bool
	archiveID    string
}

type pipelineState struct {
	mu        sync.Mutex
	sessionID string
	archive   *archive.ArchiveSession
	counter   *tokens.Counter
	seq       int
	results   map[int]*resultInfo
	active    map[int]bool
	byKey     map[string][]int
}

func newPipelineState(sessionID string) *pipelineState {
	m := &pipelineState{sessionID: sessionID}
	m.results = map[int]*resultInfo{}
	m.active = map[int]bool{}
	m.byKey = map[string][]int{}
	return m
}

func (p *pipelineState) configure(cfg PipelineConfig) {
	p.lock()
	defer p.unlock()
	if cfg.Archive != nil {
		p.archive = cfg.Archive
	}
	if cfg.Counter != nil {
		p.counter = cfg.Counter
	}
}

func (p *pipelineState) lock()   { p.mu.Lock() }
func (p *pipelineState) unlock() { p.mu.Unlock() }

func (p *pipelineState) invalidate() {
	p.lock()
	defer p.unlock()
	p.active = map[int]bool{}
	p.byKey = map[string][]int{}
	p.results = map[int]*resultInfo{}
}

func (p *pipelineState) tokenizer() *tokens.Counter {
	if p.counter == nil {
		p.counter = tokens.New()
	}
	return p.counter
}

func (e *engine) syncActiveContext(messages []agent.Message) {
	if e == nil || e.pipeline == nil {
		return
	}
	p := e.pipeline
	p.lock()
	defer p.unlock()
	calls := map[string]agent.ToolCall{}
	for _, m := range messages {
		if m.Role == "assistant" {
			for _, call := range m.ToolCalls {
				calls[call.ID] = call
			}
		}
	}
	for _, info := range p.results {
		info.active = false
	}
	p.active = map[int]bool{}
	p.byKey = map[string][]int{}
	for _, m := range messages {
		if m.Role != "tool" {
			continue
		}
		seq, header, body, ok := parseResultHeader(m.Content)
		if !ok {
			continue
		}
		call, hasCall := calls[m.ToolCallID]
		info := p.results[seq]
		if info == nil {
			info = &resultInfo{seq: seq}
			p.results[seq] = info
		}
		info.toolName = header.tool
		if hasCall {
			info.toolName = call.Name
			info.argsSig = string(call.Arguments)
		}
		complete := header.fields["identical_to"] == "" && !strings.Contains(header.first, "model_reduced=true")
		if strings.Contains(header.first, "identical_to=") || strings.Contains(header.first, "model_reduced=true") {
			complete = false
		}
		info.completeBody = complete
		info.outputHash = header.fields["output_hash"]
		if info.outputHash == "" && body != "" {
			info.outputHash = hashLabel(body)
		}
		info.key = ""
		if complete && (info.toolName == "terminal" || info.toolName == "process") {
			if key, ok := dedupeKeyForHeader(info.toolName, info.argsSig, header.fields, info.outputHash); ok {
				info.key = key
			}
		}
		info.active = true
		p.active[seq] = true
		if info.key != "" && info.completeBody {
			p.byKey[info.key] = append(p.byKey[info.key], seq)
		}
	}
	if p.seq < 1 {
		for seq := range p.results {
			if seq > p.seq {
				p.seq = seq
			}
		}
	}
}

func (p *pipelineState) findActiveComplete(key string) int {
	for _, seq := range p.byKey[key] {
		info := p.results[seq]
		if info != nil && info.active && info.completeBody {
			return seq
		}
	}
	return 0
}

type headerInfo struct {
	seq    int
	tool   string
	fields map[string]string
	first  string
}

func parseResultHeader(content string) (int, headerInfo, string, bool) {
	first := content
	body := ""
	if idx := strings.IndexByte(content, '\n'); idx >= 0 {
		first = content[:idx]
		body = content[idx+1:]
	}
	if !strings.HasPrefix(first, "T") || !strings.Contains(first, " | ") {
		return 0, headerInfo{}, "", false
	}
	parts := strings.Split(first, " | ")
	seq, err := strconv.Atoi(strings.TrimPrefix(parts[0], "T"))
	if err != nil || seq <= 0 || len(parts) < 2 {
		return 0, headerInfo{}, "", false
	}
	fields := map[string]string{}
	for _, part := range parts[2:] {
		if key, value, ok := strings.Cut(part, "="); ok {
			fields[unescapeField(key)] = unescapeField(value)
		}
	}
	return seq, headerInfo{seq: seq, tool: unescapeField(parts[1]), fields: fields, first: first}, body, true
}

func dedupeKeyForHeader(tool, argsSig string, fields map[string]string, outputHash string) (string, bool) {
	if fields["error"] != "" {
		return "", false
	}
	status := ""
	if tool == "terminal" {
		if fields["status"] == "running" {
			return "", false
		}
		exit, ok := fields["exit"]
		if !ok || exit != "0" {
			return "", false
		}
		status = "exit=0"
	} else {
		st := fields["status"]
		if st != "" && !processSuccessStatus(st) {
			return "", false
		}
		status = "status=" + st
	}
	if outputHash == "" {
		return "", false
	}
	return tool + "\x00" + argsSig + "\x00" + outputHash + "\x00" + status, true
}

func processSuccessStatus(status string) bool {
	lower := strings.ToLower(status)
	if strings.Contains(lower, "running") || strings.Contains(lower, "failed") {
		return false
	}
	if idx := strings.Index(lower, "exit "); idx >= 0 {
		rest := lower[idx+5:]
		digits := ""
		for _, r := range rest {
			if r >= '0' && r <= '9' {
				digits += string(r)
			} else {
				break
			}
		}
		if digits != "" && digits != "0" {
			return false
		}
	}
	return true
}

func hashCode(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func hashLabel(text string) string {
	h := hashCode([]byte(text))
	if len(h) > 16 {
		return h[:16]
	}
	return h
}

func (p *pipelineState) recordID(seq int, callID, toolName string) string {
	sum := sha256.Sum256([]byte(p.sessionID + "\x00" + strconv.Itoa(seq) + "\x00" + callID + "\x00" + toolName))
	return "arc-" + hex.EncodeToString(sum[:])[:16]
}

// ProcessToolResult produces a deterministic model-facing representation for
// one completed tool result. Original captured output is archived first; when
// the archive is unavailable the complete available result is returned so no
// information is lost.
func (e *engine) ProcessToolResult(ctx context.Context, req agent.ToolResultRequest) (agent.ToolResultResult, error) {
	if e == nil || e.pipeline == nil {
		return agent.ToolResultResult{ModelOutput: fallbackModelOutput(req)}, nil
	}
	if err := ctx.Err(); err != nil {
		return agent.ToolResultResult{}, err
	}
	p := e.pipeline
	p.lock()
	defer p.unlock()
	p.seq++
	seq := p.seq
	counter := p.tokenizer()

	artifact := decodeArtifact(req.ArtifactData)
	proc := decodeMap(req.ProcessData)
	meta, rawBody, rawMeta := extractToolMeta(req.ToolName, req.RawOutput, proc)
	bodyOriginal := rawBody
	switch req.ToolName {
	case "read_file":
		if req.OriginalOutput != "" || artifact.hasKey("content") || artifact.hasKey("path") {
			bodyOriginal = req.OriginalOutput
			if bodyOriginal == "" && artifact.Path == "" {
				bodyOriginal = rawBody
			}
		}
		if artifact.hasKey("path") {
			bodyOriginal = req.OriginalOutput
		}
	case "terminal":
		if meta.HasProcessOutput {
			bodyOriginal = meta.ProcessOutput
		}
	case "process":
		bodyOriginal = rawBody
	default:
		if artifact.Content != "" {
			bodyOriginal = artifact.Content
		} else {
			bodyOriginal = req.RawOutput
		}
	}

	archiveOriginal := bodyOriginal
	archiveRecordType := "tool_result"
	archiveFilePath, archiveReadRange := "", ""
	var exitPtr *int
	archiveMeta := map[string]any{
		"tool_call_id": req.CallID,
		"tool_name":    req.ToolName,
		"sequence":     seq,
		"output_hash":  hashLabel(bodyOriginal),
	}
	if req.Error != "" {
		archiveMeta["error"] = req.Error
	}
	if len(req.Arguments) > 0 {
		archiveMeta["arguments"] = string(req.Arguments)
	}
	switch req.ToolName {
	case "read_file":
		archiveRecordType = "file_read"
		archiveFilePath = artifact.Path
		archiveReadRange = artifact.readRange(req.Arguments)
		archiveMeta["file_path"] = archiveFilePath
		archiveMeta["read_range"] = archiveReadRange
		archiveMeta["version"] = artifact.Version
		if artifact.ResultVersion != "" {
			archiveMeta["result_version"] = artifact.ResultVersion
		}
		if artifact.BaseVersion != "" {
			archiveMeta["base_version"] = artifact.BaseVersion
		}
		if artifact.Mode != "" {
			archiveMeta["mode"] = artifact.Mode
		}
		if artifact.AffectedRange != "" {
			archiveMeta["affected_range"] = artifact.AffectedRange
		}
		if artifact.hasKey("content") {
			archiveMeta["offset"] = artifact.Offset
			archiveMeta["next_offset"] = artifact.NextOffset
			archiveMeta["total_lines"] = artifact.TotalLines
			archiveMeta["file_bytes"] = artifact.FileBytes
			archiveMeta["page_truncated"] = artifact.Truncated
		}
	case "terminal":
		archiveRecordType = "command_execution"
		archiveFilePath = meta.Command
		if archiveFilePath == "" {
			if cmd, _, _ := parseTerminalArgs(req.Arguments); cmd != "" {
				archiveFilePath = cmd
			}
		}
		archiveMeta["command"] = archiveFilePath
		if meta.HasExit {
			archiveMeta["exit_status"] = meta.ExitCode
		} else {
			archiveMeta["exit_status"] = nil
		}
		archiveMeta["duration_ms"] = meta.DurationMS
		archiveMeta["process_id"] = meta.ProcessID
		archiveMeta["output_file"] = meta.OutputFile
		archiveMeta["capture_truncated"] = meta.CaptureTruncated
		archiveMeta["output_truncated"] = meta.Truncated
		archiveMeta["model_output_truncated"] = meta.ModelOutputTruncated
		archiveMeta["rtk_applied"] = meta.RTKApplied
		if meta.RTKFilter != "" {
			archiveMeta["rtk_filter"] = meta.RTKFilter
		}
		if meta.Sandbox != "" {
			archiveMeta["sandbox"] = meta.Sandbox
		}
		if meta.HasExit {
			exit := meta.ExitCode
			exitPtr = &exit
		}
	case "process":
		archiveFilePath = meta.OutputFile
		if archiveFilePath == "" {
			archiveFilePath = meta.ProcessID
		}
		archiveFilePath = ""
		archiveMeta["process_id"] = meta.ProcessID
		archiveMeta["status"] = meta.Status
		archiveMeta["action"] = processAction(req.Arguments)
		archiveMeta["offset"] = rawMeta["offset"]
		archiveMeta["next_offset"] = rawMeta["next_offset"]
	}

	archiveOK := false
	archiveRef := ""
	if p.archive != nil {
		if p.archive.IsDisabled() {
			archiveOK = false
		} else {
			rec, err := p.archive.AddDetailedRecord(p.recordID(seq, req.CallID, req.ToolName), archiveRecordType, archiveOriginal, archiveMeta, req.CallID, archiveFilePath, archiveReadRange, req.ToolName, exitPtr)
			if err != nil {
				archiveOK = false
			} else {
				archiveOK = true
				archiveRef = rec.ID
			}
		}
	}
	if !archiveOK {
		// If the pipeline is configured with an archive but cannot persist the
		// original, tell session persistence not to retry and fail the turn.
		result := agent.ToolResultResult{ModelOutput: fallbackModelOutput(req)}
		if p.archive != nil {
			result.ArchiveRecordID = "unavailable"
			result.ArchiveOutput = archiveOriginal
		}
		if req.ToolName == "read_file" && !req.Failed && (artifact.Mode == "diff" || artifact.Mode == "unchanged") {
			result.ModelOutput = rawOutputForReadFallback(req, artifact)
		}
		// Falls back to complete available result without model-facing
		// reductions whenever the archive cannot guarantee recovery.
		return result, nil
	}

	result := agent.ToolResultResult{
		ArchiveOutput:   archiveOriginal,
		ArchiveRecordID: archiveRef,
	}
	metaJSON, _ := json.Marshal(archiveMeta)
	result.ArchiveMetadata = metaJSON

	// Read-file results are already version-aware and paginated by the tool.
	if req.ToolName == "read_file" && !req.Failed {
		raw := req.RawOutput
		mode := artifact.Mode
		if mode == "diff" {
			if archiveRef != "" {
				raw = insertReadRef(raw, archiveRef)
			}
			result.ModelOutput = raw
			p.storeResult(seq, req, infoSeed{tool: "read_file", archiveID: archiveRef})
			return result, nil
		}
		if mode == "unchanged" {
			result.ModelOutput = raw
			p.storeResult(seq, req, infoSeed{tool: "read_file", archiveID: archiveRef})
			return result, nil
		}
		result.ModelOutput = raw
		p.storeResult(seq, req, infoSeed{tool: "read_file", archiveID: archiveRef})
		return result, nil
	}

	rawFallback := fallbackModelOutput(req)
	var model string
	var completeBody bool
	var chosenKey string
	var bodyHashLabel string

	if meta.Status == "running" && !req.Failed {
		if req.ToolName == "terminal" || req.ToolName == "process" {
			hdr := buildCompactHeader(seq, req.ToolName, meta, rawMeta, req.Error, adaptiveResult{Body: bodyOriginal}, archiveRef, bodyOutputHash(bodyOriginal), "")
			candidate := hdr
			if bodyOriginal != "" {
				candidate += "\n" + bodyOriginal
			}
			model = candidate
		}
		if model == "" {
			model = rawFallback
		}
		result.ModelOutput = model
		p.storeResult(seq, req, infoSeed{tool: req.ToolName, archiveID: archiveRef})
		return result, nil
	}

	if req.Failed {
		// Failures and cancellation must remain explicit; failures are never
		// deduplicated even when their text matches.
		if req.RawOutput == "" {
			result.ModelOutput = rawFallback
			p.storeResult(seq, req, infoSeed{tool: req.ToolName, archiveID: archiveRef})
			return result, nil
		}
		prefix := "tool error: " + escapeField(req.Error)
		if req.Error == "" {
			prefix = "tool error"
		}
		if req.ToolName == "terminal" || req.ToolName == "process" {
			budget := adaptiveBudget(counter, req, req.ToolName)
			adapt := adaptOutputBody(counter, bodyOriginal, budget, archiveRef)
			parts := []string{prefix}
			if meta.HasExit {
				parts = append(parts, "exit="+strconv.Itoa(meta.ExitCode))
			}
			if meta.HasDuration {
				parts = append(parts, "duration="+formatDuration(meta.DurationMS))
			}
			if adapt.Reduced {
				parts = append(parts, "model_reduced=true")
				if adapt.OmittedLines > 0 {
					parts = append(parts, "lines_omitted="+strconv.Itoa(adapt.OmittedLines))
				}
			}
			if archiveRef != "" {
				parts = append(parts, "ref="+escapeField(archiveRef))
			}
			candidate := strings.Join(parts, " | ")
			if adapt.Body != "" {
				candidate += "\n" + adapt.Body
			}
			if counter.CountText(candidate) < counter.CountText(rawFallback) {
				model = candidate
			}
		}
		if model == "" {
			model = rawFallback
		}
		result.ModelOutput = model
		p.storeResult(seq, req, infoSeed{tool: req.ToolName, archiveID: archiveRef})
		return result, nil
	}

	// Successful deterministic tools can be deduplicated against an identical
	// result that is still present in active model context.
	if (req.ToolName == "terminal" || req.ToolName == "process") && bodyOriginal != "" {
		bodyHashLabel = bodyOutputHash(bodyOriginal)
		if key, ok := dedupeKeyForHeader(req.ToolName, string(req.Arguments), headerFieldsForMeta(req.ToolName, meta, rawMeta), bodyHashLabel); ok {
			chosenKey = key
			if root := p.findActiveComplete(key); root > 0 {
				hdr := buildDedupeHeader(seq, req.ToolName, meta, rawMeta, archiveRef, bodyHashLabel, root)
				fullCandidate := rawFallback
				if counter.CountText(hdr) < counter.CountText(fullCandidate) {
					model = hdr
					completeBody = false
					result.ModelOutput = model
					p.storeResult(seq, req, infoSeed{tool: req.ToolName, argsSig: string(req.Arguments), outputHash: bodyHashLabel, key: chosenKey, completeBody: false, archiveID: archiveRef})
					return result, nil
				}
			}
		}
	}

	// Build compact and adaptively reduced candidates.
	budget := adaptiveBudget(counter, req, req.ToolName)
	adapt := adaptOutputBody(counter, bodyOriginal, budget, archiveRef)
	fullBody := bodyOriginal
	if !adapt.Reduced && adapt.Body != "" {
		fullBody = adapt.Body
	}
	fullAdapt := adaptiveResult{Body: fullBody}
	compactFull := buildCompactResult(seq, req, meta, rawMeta, fullAdapt, archiveRef, bodyHashLabel)
	compactReduced := compactFull
	if adapt.Reduced {
		compactReduced = buildCompactResult(seq, req, meta, rawMeta, adapt, archiveRef, bodyHashLabel)
	}
	candidates := []struct {
		text string
		kind int // 0 raw, 1 compact full, 2 compact reduced
	}{}
	if rawFallback != "" {
		candidates = append(candidates, struct {
			text string
			kind int
		}{rawFallback, 0})
	}
	if compactFull != "" {
		candidates = append(candidates, struct {
			text string
			kind int
		}{compactFull, 1})
	}
	if adapt.Reduced && compactReduced != compactFull && compactReduced != "" {
		candidates = append(candidates, struct {
			text string
			kind int
		}{compactReduced, 2})
	}
	if len(candidates) == 0 {
		result.ModelOutput = ""
		completeBody = bodyOriginal == ""
		p.storeResult(seq, req, infoSeed{tool: req.ToolName, argsSig: string(req.Arguments), outputHash: bodyHashLabel, key: chosenKey, completeBody: completeBody, archiveID: archiveRef})
		return result, nil
	}
	best := candidates[0]
	bestTokens := counter.CountText(best.text)
	rawWasTruncated := meta.ModelOutputTruncated || meta.CaptureTruncated || meta.Truncated || req.ToolName == "terminal" && meta.HasProcessOutput && rawBody != bodyOriginal
	for _, cand := range candidates[1:] {
		tokensCount := counter.CountText(cand.text)
		if tokensCount < bestTokens {
			best, bestTokens = cand, tokensCount
		}
	}
	// If the tool already lost diagnostics at a fixed capture limit, prefer a
	// deterministic reduced representation that preserves diagnostic lines over
	// an old fixed-prefix truncation even when its token count is slightly
	// higher than the already-truncated raw fallback.
	if best.kind == 0 && adapt.Reduced && rawWasTruncated {
		if adapt.Body != bodyOriginal {
			best = struct {
				text string
				kind int
			}{compactReduced, 2}
			bestTokens = counter.CountText(best.text)
		}
	}
	_ = bestTokens
	model = best.text
	switch best.kind {
	case 0:
		if req.ToolName == "terminal" || req.ToolName == "process" {
			completeBody = !rawWasTruncated && rawBody == bodyOriginal
		} else {
			completeBody = true
		}
	case 1:
		completeBody = !meta.CaptureTruncated
	case 2:
		completeBody = false
	}
	result.ModelOutput = model
	p.storeResult(seq, req, infoSeed{tool: req.ToolName, argsSig: string(req.Arguments), outputHash: bodyHashLabel, key: chosenKey, completeBody: completeBody, archiveID: archiveRef})
	return result, nil
}

type infoSeed struct {
	tool         string
	argsSig      string
	outputHash   string
	key          string
	completeBody bool
	archiveID    string
}

func (p *pipelineState) storeResult(seq int, req agent.ToolResultRequest, seed infoSeed) {
	if seed.tool == "" {
		seed.tool = req.ToolName
	}
	info := &resultInfo{
		seq:          seq,
		toolName:     seed.tool,
		argsSig:      seed.argsSig,
		outputHash:   seed.outputHash,
		key:          seed.key,
		completeBody: seed.completeBody,
		active:       true,
		archiveID:    seed.archiveID,
	}
	p.results[seq] = info
	p.active[seq] = true
	if info.key != "" && info.completeBody {
		p.byKey[info.key] = append(p.byKey[info.key], seq)
	}
}

func fallbackModelOutput(req agent.ToolResultRequest) string {
	if req.Failed {
		if req.RawOutput != "" {
			return "tool error: " + req.Error + "\n" + req.RawOutput
		}
		return "tool error: " + req.Error
	}
	return req.RawOutput
}

func rawOutputForReadFallback(req agent.ToolResultRequest, artifact artifactInfo) string {
	if req.RawOutput != "" && artifact.Mode != "diff" && artifact.Mode != "unchanged" {
		return req.RawOutput
	}
	if artifact.Path == "" {
		return req.RawOutput
	}
	out := fmt.Sprintf("path: %s\nlines: %d\nfile_bytes: %d\noffset: %d\nnext_offset: %d\ntruncated: %t\nversion: %s\n%s", artifact.Path, artifact.TotalLines, artifact.FileBytes, artifact.Offset, artifact.NextOffset, artifact.Truncated, artifact.ResultVersion, artifact.Content)
	if artifact.Truncated {
		out += "\n[output limit reached; request a smaller page]"
	}
	return out
}

func insertReadRef(raw, ref string) string {
	lines := strings.Split(raw, "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, "path:") || strings.HasPrefix(line, "lines:") || strings.HasPrefix(line, "file_bytes:") ||
			strings.HasPrefix(line, "offset:") || strings.HasPrefix(line, "next_offset:") || strings.HasPrefix(line, "truncated:") ||
			strings.HasPrefix(line, "version:") || strings.HasPrefix(line, "base_version:") || strings.HasPrefix(line, "result_version:") ||
			strings.HasPrefix(line, "affected_range:") || strings.HasPrefix(line, "unchanged:") || strings.HasPrefix(line, "content_omitted:") ||
			strings.HasPrefix(line, "mode:") || strings.HasPrefix(line, "diff:") || strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ ") ||
			strings.HasPrefix(line, "@@ ") || strings.HasPrefix(line, "ref:") {
			continue
		}
		if i == 0 {
			break
		}
		lines = append(lines[:i], append([]string{"ref: " + ref}, lines[i:]...)...)
		return strings.Join(lines, "\n")
	}
	return "ref: " + ref + "\n" + raw
}

type artifactInfo struct {
	Path          string
	Content       string
	Diff          string
	Kind          string
	Mode          string
	Version       string
	BaseVersion   string
	ResultVersion string
	AffectedRange string
	Offset        int
	NextOffset    int
	TotalLines    int
	FileBytes     int
	Truncated     bool
	fields        map[string]any
}

func (a artifactInfo) hasKey(key string) bool {
	if a.fields == nil {
		return false
	}
	_, ok := a.fields[key]
	return ok
}

func (a artifactInfo) readRange(raw json.RawMessage) string {
	var input struct {
		Path   string `json:"path"`
		Offset int    `json:"offset"`
		Limit  int    `json:"limit"`
	}
	if json.Unmarshal(raw, &input) == nil && (input.Offset != 0 || input.Limit != 0) {
		return fmt.Sprintf("%d:%d", input.Offset, input.Limit)
	}
	return ""
}

func decodeArtifact(raw json.RawMessage) artifactInfo {
	if len(raw) == 0 {
		return artifactInfo{}
	}
	var fields map[string]any
	if json.Unmarshal(raw, &fields) != nil {
		return artifactInfo{}
	}
	return artifactInfo{
		Path:          stringValue(fields, "path"),
		Content:       stringValue(fields, "content"),
		Diff:          stringValue(fields, "diff"),
		Kind:          stringValue(fields, "kind"),
		Mode:          stringValue(fields, "mode"),
		Version:       stringValue(fields, "version"),
		BaseVersion:   stringValue(fields, "base_version"),
		ResultVersion: stringValue(fields, "result_version"),
		AffectedRange: stringValue(fields, "affected_range"),
		Offset:        intValue(fields, "offset"),
		NextOffset:    intValue(fields, "next_offset"),
		TotalLines:    intValue(fields, "total_lines"),
		FileBytes:     intValue(fields, "file_bytes"),
		Truncated:     boolValue(fields, "truncated"),
		fields:        fields,
	}
}

func decodeMap(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	var fields map[string]any
	if json.Unmarshal(raw, &fields) != nil {
		return nil
	}
	return fields
}

func stringValue(fields map[string]any, key string) string {
	if fields == nil {
		return ""
	}
	if value, ok := fields[key]; ok {
		if s, ok := value.(string); ok {
			return s
		}
	}
	return ""
}

func intValue(fields map[string]any, key string) int {
	return int(int64Value(fields, key))
}

func int64Value(fields map[string]any, key string) int64 {
	if fields == nil {
		return 0
	}
	value, ok := fields[key]
	if !ok {
		return 0
	}
	switch v := value.(type) {
	case float64:
		return int64(v)
	case int:
		return int64(v)
	case int64:
		return v
	case json.Number:
		n, _ := v.Int64()
		return n
	case string:
		n, _ := strconv.ParseInt(v, 10, 64)
		return n
	}
	return 0
}

func boolValue(fields map[string]any, key string) bool {
	if fields == nil {
		return false
	}
	value, ok := fields[key]
	if !ok {
		return false
	}
	switch v := value.(type) {
	case bool:
		return v
	case string:
		b, _ := strconv.ParseBool(v)
		return b
	}
	return false
}

type toolMeta struct {
	ProcessID            string
	OutputFile           string
	Status               string
	Command              string
	ExitCode             int
	HasExit              bool
	DurationMS           int64
	HasDuration          bool
	OutputBytes          int64
	HasBytes             bool
	Truncated            bool
	CaptureTruncated     bool
	ModelOutputTruncated bool
	RTKApplied           bool
	RTKFilter            string
	RTKOrigBytes         int64
	RTKCompBytes         int64
	RTKSavedTokens       int64
	HasRTKSaved          bool
	Sandbox              string
	HasProcessOutput     bool
	ProcessOutput        string
}

var knownMetaKeys = map[string]bool{
	"process_id": true, "exit_code": true, "duration_ms": true, "output_bytes": true,
	"truncated": true, "output_file": true, "status": true, "offset": true,
	"next_offset": true, "rtk_applied": true, "rtk_filter": true,
	"rtk_original_bytes": true, "rtk_compressed_bytes": true,
	"rtk_original_tokens": true, "rtk_compressed_tokens": true,
	"rtk_saved_tokens": true, "sandbox": true, "model_output_truncated": true,
}

func parseKV(line string) (string, string, bool) {
	idx := strings.IndexByte(line, ':')
	if idx <= 0 {
		return "", "", false
	}
	key := strings.TrimSpace(line[:idx])
	if !knownMetaKeys[key] {
		return "", "", false
	}
	value := strings.TrimSpace(line[idx+1:])
	return key, value, true
}

func splitMetaBody(raw string) (map[string]string, string) {
	meta := map[string]string{}
	lines := strings.Split(raw, "\n")
	idx := 0
	for idx < len(lines) {
		line := lines[idx]
		if strings.HasPrefix(line, "output (") && strings.HasSuffix(strings.TrimSpace(line), ":") {
			idx++
			break
		}
		key, value, ok := parseKV(line)
		if !ok {
			break
		}
		meta[key] = value
		idx++
	}
	if idx >= len(lines) {
		return meta, ""
	}
	return meta, strings.Join(lines[idx:], "\n")
}

func parseTerminalArgs(raw json.RawMessage) (string, string, bool) {
	var input struct {
		Command string `json:"command"`
		WorkDir string `json:"workdir"`
	}
	if json.Unmarshal(raw, &input) != nil {
		return "", "", false
	}
	return input.Command, input.WorkDir, true
}

func extractToolMeta(tool, raw string, proc map[string]any) (toolMeta, string, map[string]string) {
	rawMeta, rawBody := splitMetaBody(raw)
	meta := toolMeta{}
	if tool == "terminal" {
		if cmd, _, ok := parseKeyFromRaw(rawMeta, "command"); ok {
			meta.Command = cmd
		}
		if proc != nil {
			meta.ProcessID = stringValue(proc, "process_id")
			meta.OutputFile = stringValue(proc, "output_file")
			meta.Status = stringValue(proc, "status")
			meta.Command = stringValue(proc, "command")
			if meta.Command == "" {
				meta.Command = stringValue(proc, "cmd")
			}
			if _, ok := proc["exit_code"]; ok {
				meta.ExitCode = intValue(proc, "exit_code")
				meta.HasExit = true
			}
			if _, ok := proc["duration_ms"]; ok {
				meta.DurationMS = int64Value(proc, "duration_ms")
				meta.HasDuration = true
			}
			if _, ok := proc["output_bytes"]; ok {
				meta.OutputBytes = int64Value(proc, "output_bytes")
				meta.HasBytes = true
			}
			meta.Truncated = boolValue(proc, "truncated")
			meta.CaptureTruncated = meta.Truncated
			meta.ModelOutputTruncated = boolValue(proc, "model_output_truncated")
			meta.RTKApplied = boolValue(proc, "rtk_applied")
			meta.RTKFilter = stringValue(proc, "rtk_filter")
			meta.RTKOrigBytes = int64Value(proc, "rtk_original_bytes")
			meta.RTKCompBytes = int64Value(proc, "rtk_compressed_bytes")
			if _, ok := proc["rtk_saved_tokens"]; ok {
				meta.RTKSavedTokens = int64Value(proc, "rtk_saved_tokens")
				meta.HasRTKSaved = true
			}
			meta.Sandbox = stringValue(proc, "sandbox")
			if output, ok := proc["output"]; ok {
				if s, ok := output.(string); ok {
					meta.HasProcessOutput = true
					meta.ProcessOutput = s
					rawBody = s
				}
			}
		} else {
			meta.ProcessID = rawMeta["process_id"]
			meta.OutputFile = rawMeta["output_file"]
			meta.Status = rawMeta["status"]
			if value, ok := rawMeta["exit_code"]; ok {
				meta.ExitCode, _ = strconv.Atoi(value)
				meta.HasExit = true
			}
			if value, ok := rawMeta["duration_ms"]; ok {
				meta.DurationMS, _ = strconv.ParseInt(value, 10, 64)
				meta.HasDuration = true
			}
			if value, ok := rawMeta["output_bytes"]; ok {
				meta.OutputBytes, _ = strconv.ParseInt(value, 10, 64)
				meta.HasBytes = true
			}
			meta.Truncated, _ = strconv.ParseBool(rawMeta["truncated"])
			meta.CaptureTruncated = meta.Truncated
			meta.ModelOutputTruncated, _ = strconv.ParseBool(rawMeta["model_output_truncated"])
			meta.RTKApplied, _ = strconv.ParseBool(rawMeta["rtk_applied"])
			meta.RTKFilter = rawMeta["rtk_filter"]
			meta.Sandbox = rawMeta["sandbox"]
			if value, ok := rawMeta["rtk_saved_tokens"]; ok {
				meta.RTKSavedTokens, _ = strconv.ParseInt(value, 10, 64)
				meta.HasRTKSaved = true
			}
			if meta.Command == "" {
				meta.Command = rawMeta["command"]
			}
		}
	}
	if tool == "process" {
		meta.ProcessID = rawMeta["process_id"]
		meta.OutputFile = rawMeta["output_file"]
		meta.Status = rawMeta["status"]
		meta.Truncated, _ = strconv.ParseBool(rawMeta["truncated"])
		if value, ok := rawMeta["output_bytes"]; ok {
			meta.OutputBytes, _ = strconv.ParseInt(value, 10, 64)
			meta.HasBytes = true
		}
	}
	return meta, rawBody, rawMeta
}

func parseKeyFromRaw(meta map[string]string, key string) (string, bool, bool) {
	value, ok := meta[key]
	return value, ok, ok
}

func headerFieldsForMeta(tool string, meta toolMeta, rawMeta map[string]string) map[string]string {
	fields := map[string]string{}
	if tool == "terminal" {
		if meta.Status != "" {
			fields["status"] = meta.Status
		}
		if meta.HasExit {
			fields["exit"] = strconv.Itoa(meta.ExitCode)
		}
	} else {
		fields["status"] = meta.Status
		if meta.Status == "" {
			fields["status"] = ""
		}
	}
	return fields
}

func bodyOutputHash(body string) string {
	if body == "" {
		return ""
	}
	return hashLabel(body)
}

func processAction(raw json.RawMessage) string {
	var input struct {
		Action string `json:"action"`
	}
	if json.Unmarshal(raw, &input) == nil {
		return input.Action
	}
	return ""
}

func escapeField(value string) string {
	replacer := strings.NewReplacer("\\", "\\\\", "|", "\\|", "\n", "\\n", "\r", "\\r")
	return replacer.Replace(value)
}

func unescapeField(value string) string {
	var b strings.Builder
	for i := 0; i < len(value); i++ {
		if value[i] != '\\' || i+1 >= len(value) {
			b.WriteByte(value[i])
			continue
		}
		i++
		switch value[i] {
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case '\\':
			b.WriteByte('\\')
		case '|':
			b.WriteByte('|')
		default:
			b.WriteByte('\\')
			b.WriteByte(value[i])
		}
	}
	return b.String()
}

func formatDuration(ms int64) string {
	seconds := float64(ms) / 1000.0
	return fmt.Sprintf("%.2fs", seconds)
}

func buildCompactHeader(seq int, tool string, meta toolMeta, rawMeta map[string]string, errText string, adapt adaptiveResult, archiveRef, outputHash, identicalTo string) string {
	parts := []string{fmt.Sprintf("T%d", seq), escapeField(tool)}
	running := meta.Status == "running"
	if tool == "terminal" {
		if running {
			parts = append(parts, "status=running")
		} else if meta.HasExit {
			parts = append(parts, "exit="+strconv.Itoa(meta.ExitCode))
		} else if rawMeta["status"] != "" {
			parts = append(parts, "status="+escapeField(rawMeta["status"]))
		}
		if meta.HasDuration {
			parts = append(parts, "duration="+formatDuration(meta.DurationMS))
		}
		if meta.HasBytes && adapt.Body != "" {
			parts = append(parts, "bytes="+strconv.FormatInt(meta.OutputBytes, 10))
		}
	} else {
		status := meta.Status
		if status == "" {
			status = rawMeta["status"]
		}
		if status != "" {
			parts = append(parts, "status="+escapeField(status))
		}
		if rawMeta["offset"] != "" {
			parts = append(parts, "offset="+escapeField(rawMeta["offset"]))
		}
		if rawMeta["next_offset"] != "" {
			parts = append(parts, "next_offset="+escapeField(rawMeta["next_offset"]))
		}
	}
	if errText != "" {
		parts = append(parts, "error="+escapeField(errText))
	}
	if tool == "terminal" && meta.CaptureTruncated {
		parts = append(parts, "capture_truncated=true", "capture_limit=4MiB")
	}
	if meta.ModelOutputTruncated {
		parts = append(parts, "capture_model_truncated=true")
	}
	if meta.RTKApplied {
		filter := meta.RTKFilter
		if filter == "" {
			filter = "applied"
		}
		parts = append(parts, "rtk="+escapeField(filter))
		if meta.RTKOrigBytes > 0 || meta.RTKCompBytes > 0 {
			parts = append(parts, fmt.Sprintf("rtk_bytes=%d->%d", meta.RTKOrigBytes, meta.RTKCompBytes))
		}
		if meta.HasRTKSaved {
			parts = append(parts, fmt.Sprintf("rtk_saved_tokens=%d", meta.RTKSavedTokens))
		}
	}
	if meta.Sandbox != "" {
		parts = append(parts, "sandbox="+escapeField(meta.Sandbox))
	}
	if tool == "terminal" {
		if meta.ProcessID != "" && (running || meta.CaptureTruncated) {
			parts = append(parts, "process_id="+escapeField(meta.ProcessID))
		}
		if meta.CaptureTruncated && meta.OutputFile != "" {
			parts = append(parts, "output_file="+escapeField(meta.OutputFile))
		}
	} else {
		if meta.ProcessID != "" && (running || meta.Truncated || rawMeta["process_id"] != "") {
			parts = append(parts, "process_id="+escapeField(meta.ProcessID))
		}
		if meta.Truncated && meta.OutputFile != "" {
			parts = append(parts, "output_file="+escapeField(meta.OutputFile))
		}
		if meta.Truncated {
			parts = append(parts, "truncated=true")
		}
	}
	if adapt.Reduced {
		parts = append(parts, "model_reduced=true")
		if adapt.OmittedLines > 0 {
			parts = append(parts, "lines_omitted="+strconv.Itoa(adapt.OmittedLines))
		}
	}
	if outputHash != "" {
		parts = append(parts, "output_hash="+outputHash)
	}
	if identicalTo != "" {
		parts = append(parts, "identical_to="+identicalTo)
	}
	if adapt.Body == "" && !adapt.Reduced && errText == "" && meta.Status != "running" && identicalTo == "" {
		parts = append(parts, "no output")
	}
	needsRef := adapt.Reduced || identicalTo != "" || meta.CaptureTruncated || meta.ModelOutputTruncated || meta.Truncated || meta.RTKApplied || meta.Status == "running"
	if archiveRef != "" && needsRef {
		parts = append(parts, "ref="+escapeField(archiveRef))
	}
	return strings.Join(parts, " | ")
}

func buildDedupeHeader(seq int, tool string, meta toolMeta, rawMeta map[string]string, archiveRef, outputHash string, rootSeq int) string {
	return buildCompactHeader(seq, tool, meta, rawMeta, "", adaptiveResult{Body: "x"}, archiveRef, outputHash, fmt.Sprintf("T%d", rootSeq))
}

func buildCompactResult(seq int, req agent.ToolResultRequest, meta toolMeta, rawMeta map[string]string, adapt adaptiveResult, archiveRef, outputHash string) string {
	if req.ToolName == "terminal" || req.ToolName == "process" {
		header := buildCompactHeader(seq, req.ToolName, meta, rawMeta, req.Error, adapt, archiveRef, outputHash, "")
		if adapt.Body == "" {
			return header
		}
		return header + "\n" + adapt.Body
	}
	// Generic tools retain their complete output when short; only a compact
	// envelope for reduced output (which necessarily includes a retrieval ref)
	// can be shorter than the original.
	if !adapt.Reduced {
		return ""
	}
	parts := []string{fmt.Sprintf("T%d", seq), escapeField(req.ToolName), "model_reduced=true"}
	if adapt.OmittedLines > 0 {
		parts = append(parts, "lines_omitted="+strconv.Itoa(adapt.OmittedLines))
	}
	if outputHash != "" {
		parts = append(parts, "output_hash="+outputHash)
	}
	if archiveRef != "" {
		parts = append(parts, "ref="+escapeField(archiveRef))
	}
	header := strings.Join(parts, " | ")
	if adapt.Body == "" {
		return header
	}
	return header + "\n" + adapt.Body
}

func adaptiveBudget(counter *tokens.Counter, req agent.ToolResultRequest, tool string) int {
	budget := 4096
	switch tool {
	case "terminal", "process":
		budget = 4096
	case "read_file":
		budget = 16384
	}
	if req.ContextWindow > 0 && req.TokensUsed >= 0 {
		remaining := req.ContextWindow - req.TokensUsed
		if remaining < 0 {
			remaining = 0
		}
		share := remaining / 4
		if share < 512 {
			share = 512
		}
		if share < budget {
			budget = share
		}
	}
	return budget
}

type adaptiveResult struct {
	Body         string
	Reduced      bool
	OmittedLines int
}

func adaptOutputBody(counter *tokens.Counter, body string, budget int, archiveRef string) adaptiveResult {
	if body == "" {
		return adaptiveResult{Body: ""}
	}
	origTokens := counter.CountText(body)
	if origTokens <= budget {
		grouped, changed := groupRepeatedLines(body)
		if changed && counter.CountText(grouped) < origTokens {
			return adaptiveResult{Body: grouped}
		}
		return adaptiveResult{Body: body}
	}
	trimmed := strings.TrimSpace(body)
	if (strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")) && json.Valid([]byte(trimmed)) {
		if reduced, omitted, ok := reduceJSONBody(counter, trimmed, budget); ok {
			return adaptiveResult{Body: reduced, Reduced: true, OmittedLines: omitted}
		}
	}
	reduced, omitted := reduceTextBody(counter, body, origTokens, budget, archiveRef)
	if reduced == body {
		return adaptiveResult{Body: body}
	}
	return adaptiveResult{Body: reduced, Reduced: true, OmittedLines: omitted}
}

func groupRepeatedLines(body string) (string, bool) {
	trailingNewline := strings.HasSuffix(body, "\n")
	lines := strings.Split(body, "\n")
	if trailingNewline {
		lines = lines[:len(lines)-1]
	}
	var out []string
	changed := false
	for i := 0; i < len(lines); {
		if isDiagnosticLine(lines[i]) {
			out = append(out, lines[i])
			i++
			continue
		}
		j := i + 1
		for j < len(lines) && lines[j] == lines[i] && !isDiagnosticLine(lines[j]) {
			j++
		}
		count := j - i
		if count >= 3 {
			out = append(out, fmt.Sprintf("%s [repeated %dx consecutively]", lines[i], count))
			changed = true
		} else {
			out = append(out, lines[i:j]...)
		}
		i = j
	}
	result := strings.Join(out, "\n")
	if trailingNewline {
		result += "\n"
	}
	return result, changed
}

func isDiagnosticLine(line string) bool {
	lower := strings.ToLower(line)
	for _, marker := range []string{
		"error", "failed", "failure", "panic", "assert", "exception", "traceback",
		"stack trace", "warning", "warn:", "exit status", "exit code", "--- fail",
		"fail\t", "\tfail", "fail ", "fatal", "undefined:", "cannot ", "unable to ", "expected ", "got:",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "at ") || strings.HasPrefix(trimmed, "#") || strings.Contains(trimmed, ".go:") || strings.Contains(trimmed, ".py:") {
		return true
	}
	return false
}

func reduceTextBody(counter *tokens.Counter, body string, origTokens, budget int, archiveRef string) (string, int) {
	trailingNewline := strings.HasSuffix(body, "\n")
	lines := strings.Split(body, "\n")
	if trailingNewline {
		lines = lines[:len(lines)-1]
	}
	if len(lines) <= 1 {
		return truncateLongBody(counter, body, budget, archiveRef), 0
	}
	refText := ""
	if archiveRef != "" {
		refText = " archived ref=" + archiveRef
	}
	diag := make([]bool, len(lines))
	diagIndices := make([]int, 0)
	diagBytes := 0
	for i, line := range lines {
		if isDiagnosticLine(line) {
			diag[i] = true
			diagIndices = append(diagIndices, i)
			diagBytes += len(line) + 1
		}
	}
	// Preserve diagnostic lines wherever they occur, then allocate the
	// remaining byte budget symmetrically to the beginning and the end.
	targetBytes := budget * 4
	if targetBytes < 512 {
		targetBytes = 512
	}
	remaining := targetBytes - diagBytes
	if remaining < 0 {
		remaining = 0
	}
	headBudget := remaining / 2
	tailBudget := remaining - headBudget
	nonDiagIndices := make([]int, 0, len(lines)-len(diagIndices))
	for i := range lines {
		if !diag[i] {
			nonDiagIndices = append(nonDiagIndices, i)
		}
	}
	headN0 := 0
	usedHead := 0
	for _, idx := range nonDiagIndices {
		cost := len(lines[idx]) + 1
		if usedHead+cost > headBudget {
			break
		}
		usedHead += cost
		headN0++
	}
	tailN0 := 0
	usedTail := 0
	for i := len(nonDiagIndices) - 1; i >= 0; i-- {
		idx := nonDiagIndices[i]
		cost := len(lines[idx]) + 1
		if usedTail+cost > tailBudget {
			break
		}
		usedTail += cost
		tailN0++
	}
	if headN0+tailN0 > len(nonDiagIndices) {
		// Head and tail selections must not overlap on short outputs.
		if headN0 > len(nonDiagIndices) {
			headN0 = len(nonDiagIndices)
		}
		tailN0 = len(nonDiagIndices) - headN0
	}

	buildCandidate := func(headKeep, tailKeep int) (string, int) {
		if headKeep > len(nonDiagIndices) {
			headKeep = len(nonDiagIndices)
		}
		if tailKeep > len(nonDiagIndices)-headKeep {
			tailKeep = len(nonDiagIndices) - headKeep
		}
		selectedCount := len(diagIndices) + headKeep + tailKeep
		selected := make([]int, 0, selectedCount)
		selected = append(selected, diagIndices...)
		selected = append(selected, nonDiagIndices[:headKeep]...)
		if tailKeep > 0 {
			selected = append(selected, nonDiagIndices[len(nonDiagIndices)-tailKeep:]...)
		}
		sort.Ints(selected)
		var b strings.Builder
		cursor := 0
		for _, idx := range selected {
			if idx < cursor {
				continue
			}
			if idx > cursor {
				fmt.Fprintf(&b, "[... %d lines omitted; full output%s]\n", idx-cursor, refText)
			}
			b.WriteString(lines[idx])
			b.WriteByte('\n')
			cursor = idx + 1
		}
		if cursor < len(lines) {
			fmt.Fprintf(&b, "[... %d lines omitted; full output%s]\n", len(lines)-cursor, refText)
		}
		omitted := len(lines) - len(selected)
		if !trailingNewline {
			return strings.TrimSuffix(b.String(), "\n"), omitted
		}
		return b.String(), omitted
	}

	splitKeep := func(total int) (int, int) {
		base := headN0 + tailN0
		if base <= 0 || total <= 0 {
			return 0, 0
		}
		if total >= base {
			return headN0, tailN0
		}
		headKeep := total * headN0 / base
		if headKeep > headN0 {
			headKeep = headN0
		}
		tailKeep := total - headKeep
		if tailKeep > tailN0 {
			tailKeep = tailN0
			headKeep = total - tailKeep
		}
		if headKeep < 0 {
			headKeep = 0
		}
		if tailKeep < 0 {
			tailKeep = 0
		}
		return headKeep, tailKeep
	}

	totalKeep := headN0 + tailN0
	headKeep, tailKeep := splitKeep(totalKeep)
	candidate, omitted := buildCandidate(headKeep, tailKeep)
	candidateTokens := counter.CountText(candidate)
	if candidateTokens > budget && totalKeep > 0 {
		// Bounded binary search over the number of non-diagnostic lines to
		// retain. Diagnostic lines are always preserved, so even K=0 keeps
		// every diagnostic line plus explicit omission markers.
		lo, hi := 0, totalKeep-1
		bestText, bestOmitted, bestTokens := candidate, omitted, candidateTokens
		zeroHead, zeroTail := splitKeep(0)
		zeroText, zeroOmitted := buildCandidate(zeroHead, zeroTail)
		zeroTokens := counter.CountText(zeroText)
		if zeroTokens <= budget || zeroTokens < bestTokens {
			bestText, bestOmitted, bestTokens = zeroText, zeroOmitted, zeroTokens
		}
		if zeroTokens <= budget {
			for lo <= hi {
				mid := lo + (hi-lo)/2
				headMid, tailMid := splitKeep(mid)
				text, omittedMid := buildCandidate(headMid, tailMid)
				tokensMid := counter.CountText(text)
				if tokensMid <= budget {
					bestText, bestOmitted, bestTokens = text, omittedMid, tokensMid
					lo = mid + 1
				} else {
					hi = mid - 1
				}
			}
		} else if len(diagIndices) == 0 {
			bestText, bestOmitted, bestTokens = zeroText, zeroOmitted, zeroTokens
		}
		candidate, omitted, candidateTokens = bestText, bestOmitted, bestTokens
	}
	if candidateTokens >= origTokens {
		return body, 0
	}
	return candidate, omitted
}

func truncateLongBody(counter *tokens.Counter, body string, budget int, archiveRef string) string {
	if counter.CountText(body) <= budget {
		return body
	}
	targetBytes := budget * 4
	if targetBytes < 1024 {
		targetBytes = 1024
	}
	if targetBytes >= len(body) {
		return body
	}
	refText := ""
	if archiveRef != "" {
		refText = " archived ref=" + archiveRef
	}
	lower := strings.ToLower(body)
	type window struct{ start, end int }
	var windows []window
	for _, marker := range []string{"error", "failed", "panic", "assert", "traceback", "exception", "warning"} {
		at := 0
		for len(windows) < 12 {
			idx := strings.Index(lower[at:], marker)
			if idx < 0 {
				break
			}
			pos := at + idx
			start := pos - 120
			if start < 0 {
				start = 0
			}
			end := pos + 280
			if end > len(body) {
				end = len(body)
			}
			windows = append(windows, window{start, end})
			at = end
		}
	}
	for i := range windows {
		if windows[i].start > 0 {
			for windows[i].start < len(body) && !utf8.RuneStart(body[windows[i].start]) {
				windows[i].start++
			}
		}
		if windows[i].end > len(body) {
			windows[i].end = len(body)
		}
		for windows[i].end > windows[i].start && windows[i].end < len(body) && !utf8.RuneStart(body[windows[i].end]) {
			windows[i].end--
		}
	}
	sort.Slice(windows, func(i, j int) bool { return windows[i].start < windows[j].start })
	headLen := targetBytes / 3
	if headLen > len(body) {
		headLen = len(body)
	}
	head := trimValidUTF8Tail(body[:headLen])
	tailStart := len(body) - targetBytes/3
	if tailStart < 0 {
		tailStart = 0
	}
	for tailStart < len(body) && !utf8.RuneStart(body[tailStart]) {
		tailStart++
	}
	tail := body[tailStart:]
	var b strings.Builder
	b.WriteString(head)
	last := len(head)
	for _, w := range windows {
		if w.start < last {
			continue
		}
		if w.start > last {
			fmt.Fprintf(&b, "\n[... %d bytes omitted; full output%s]\n", w.start-last, refText)
		}
		b.WriteString(body[w.start:w.end])
		last = w.end
	}
	if last < tailStart {
		fmt.Fprintf(&b, "\n[... %d bytes omitted; full output%s]\n", tailStart-last, refText)
	}
	if tailStart > last {
		b.WriteString(tail)
	}
	result := b.String()
	if counter.CountText(result) >= counter.CountText(body) {
		return body
	}
	return result
}

func trimValidUTF8Tail(value string) string {
	for len(value) > 0 && !utf8.ValidString(value) {
		value = value[:len(value)-1]
	}
	return value
}

func reduceJSONBody(counter *tokens.Counter, body string, budget int) (string, int, bool) {
	var parsed any
	if err := json.Unmarshal([]byte(body), &parsed); err != nil {
		return "", 0, false
	}
	compact, err := json.Marshal(parsed)
	if err != nil {
		return "", 0, false
	}
	if counter.CountText(string(compact)) <= budget {
		return string(compact), 0, true
	}
	arrayLen := 0
	if items, ok := parsed.([]any); ok {
		arrayLen = len(items)
	}
	keys := 0
	if object, ok := parsed.(map[string]any); ok {
		keys = len(object)
	}
	maxItems := 64
	maxString := 1024
	for attempt := 0; attempt < 12; attempt++ {
		pruned := pruneJSONValue(parsed, maxItems, maxString, 0)
		wrapper := map[string]any{
			"truncated": true,
			"reason":    "model output reduced; full original archived",
			"data":      pruned,
		}
		if arrayLen > 0 {
			wrapper["original_length"] = arrayLen
		}
		if keys > 0 {
			wrapper["original_keys"] = keys
		}
		candidate, err := json.Marshal(wrapper)
		if err == nil && counter.CountText(string(candidate)) <= budget {
			omitted := arrayLen - maxItems*2
			if omitted < 0 {
				omitted = 0
			}
			return string(candidate), omitted, true
		}
		maxItems /= 2
		maxString /= 2
		if maxItems < 1 {
			maxItems = 1
		}
		if maxString < 32 {
			maxString = 32
		}
		if maxItems == 1 && maxString == 32 {
			break
		}
	}
	pruned := pruneJSONValue(parsed, 1, 32, 0)
	wrapper := map[string]any{"truncated": true, "reason": "model output reduced; full original archived", "data": pruned}
	candidate, err := json.Marshal(wrapper)
	if err != nil {
		return "", 0, false
	}
	if counter.CountText(string(candidate)) >= counter.CountText(body) {
		return "", 0, false
	}
	return string(candidate), max(arrayLen-2, 0), true
}

func pruneJSONValue(value any, maxItems, maxString, depth int) any {
	if depth > 8 {
		return "[depth limit]"
	}
	switch v := value.(type) {
	case []any:
		if len(v) <= maxItems*2 {
			out := make([]any, len(v))
			for i, item := range v {
				out[i] = pruneJSONValue(item, maxItems, maxString, depth+1)
			}
			return out
		}
		out := make([]any, 0, maxItems*2+1)
		for i := 0; i < maxItems; i++ {
			out = append(out, pruneJSONValue(v[i], maxItems, maxString, depth+1))
		}
		out = append(out, map[string]any{"omitted_items": len(v) - maxItems*2})
		for i := len(v) - maxItems; i < len(v); i++ {
			out = append(out, pruneJSONValue(v[i], maxItems, maxString, depth+1))
		}
		return out
	case map[string]any:
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		out := make(map[string]any, len(v))
		for _, key := range keys {
			out[key] = pruneJSONValue(v[key], maxItems, maxString, depth+1)
		}
		return out
	case string:
		if len(v) > maxString {
			cut := maxString
			for cut > 0 && !utf8.RuneStart(v[cut]) {
				cut--
			}
			return v[:cut] + fmt.Sprintf("…[%d bytes omitted]", len(v)-cut)
		}
		return v
	default:
		return v
	}
}
