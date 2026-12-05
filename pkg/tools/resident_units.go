package tools

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/session"
)

var jobNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

type residentDefinition struct {
	Type     string `json:"type"`
	Command  string `json:"command"`
	Workdir  string `json:"workdir,omitempty"`
	Interval int    `json:"interval_seconds,omitempty"`
	Watch    string `json:"watch,omitempty"`
}

type residentUnit struct {
	residentDefinition
	Name      string    `json:"name"`
	LastJob   string    `json:"last_job,omitempty"`
	LastStart time.Time `json:"last_start,omitzero"`
	Stamp     string    `json:"stamp,omitempty"`
}

type residentUnits struct {
	Agent      string                `json:"agent"`
	Workspace  string                `json:"workspace"`
	SessionKey string                `json:"session_key"`
	Scope      *session.SessionScope `json:"scope,omitempty"`
	Origin     bus.InboundContext    `json:"origin"`
	Units      []residentUnit        `json:"units"`
}

type UnitsTool struct{ shell *ShellTool }

func NewUnitsTool(shell *ShellTool) *UnitsTool { return &UnitsTool{shell: shell} }
func (t *UnitsTool) Name() string              { return "units_apply" }
func (t *UnitsTool) Description() string {
	return "Manage persistent services, recurring timers and file watches from .alice/units/*.json in the workspace. Use action=list for status or help units for the file format."
}
func (t *UnitsTool) Parameters() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{
		"action": map[string]any{"type": "string", "enum": []string{"apply", "list"}, "description": "Defaults to apply."},
	}}
}

func (t *UnitsTool) Execute(ctx context.Context, args map[string]any) *ToolResult {
	d := t.shell.durable
	if d == nil || !d.active.Load() || !t.shell.exec.allowsChannel(ToolChannel(ctx)) {
		return ErrorResult("resident programs are unavailable in this context")
	}
	scope := t.shell.jobScope(ctx)
	path := filepath.Join(d.root, fmt.Sprintf("units-%x.json", sha256.Sum256([]byte(scope.agentID+"\x00"+scope.workspace))))
	d.unitsMu.Lock()
	defer d.unitsMu.Unlock()
	old, err := readResidentUnits(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return ErrorResult(err.Error())
	}
	if args["action"] == "list" {
		return d.unitsResult(old.Units, nil)
	}
	if action := stringArg(args, "action"); action != "" && action != "apply" {
		return ErrorResult("expected action apply or list")
	}
	origin, ok := ctx.Value(jobOriginKey{}).(bus.InboundContext)
	if !ok || ToolSessionKey(ctx) == "" {
		return ErrorResult("applying resident programs requires a chat context")
	}
	units, err := t.readDefinitions()
	if err != nil {
		return ErrorResult(err.Error())
	}
	prior := make(map[string]residentUnit, len(old.Units))
	for _, unit := range old.Units {
		prior[unit.Name] = unit
	}
	var stop, removed []string
	for i, unit := range units {
		before, exists := prior[unit.Name]
		delete(prior, unit.Name)
		if exists && before.residentDefinition == unit.residentDefinition {
			units[i] = before
		} else if exists && before.LastJob != "" {
			units[i].LastJob = before.LastJob
			stop = append(stop, before.LastJob)
		}
	}
	for _, unit := range prior {
		removed = append(removed, unit.Name)
		if unit.LastJob != "" {
			stop = append(stop, unit.LastJob)
		}
	}
	next := residentUnits{Agent: scope.agentID, Workspace: scope.workspace, SessionKey: ToolSessionKey(ctx),
		Scope: ToolSessionScope(ctx), Origin: origin, Units: units}
	if err := saveResidentUnits(path, next); err != nil {
		return ErrorResult(err.Error())
	}
	for _, id := range stop {
		if job, err := d.load(id); err == nil && job.Status == "running" {
			if err := writeJobFile(filepath.Join(d.root, id, "stop"), nil); err != nil {
				return ErrorResult(fmt.Sprintf("definitions saved, but stopping %s failed: %v", id, err))
			}
		}
	}
	return d.unitsResult(next.Units, removed)
}

func (t *UnitsTool) readDefinitions() ([]residentUnit, error) {
	workspace := t.shell.exec.workingDir
	dir, err := validatePathWithAllowPaths(".alice/units", workspace, true, nil)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return []residentUnit{}, nil
	}
	if err != nil {
		return nil, err
	}
	units := []residentUnit{}
	for _, entry := range entries {
		name, jsonFile := strings.CutSuffix(entry.Name(), ".json")
		if !jsonFile || entry.IsDir() {
			continue
		}
		if !jobNamePattern.MatchString(name) || !entry.Type().IsRegular() || len(units) >= 32 {
			return nil, fmt.Errorf("invalid resident unit %q or too many definitions", entry.Name())
		}
		path := filepath.Join(dir, entry.Name())
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		decoder := json.NewDecoder(io.LimitReader(f, 64<<10))
		decoder.DisallowUnknownFields()
		unit := residentUnit{Name: name}
		err = decoder.Decode(&unit.residentDefinition)
		if err == nil {
			var extra any
			if decoder.Decode(&extra) != io.EOF {
				err = fmt.Errorf("expected exactly one JSON object")
			}
		}
		_ = f.Close()
		if err != nil || strings.TrimSpace(unit.Command) == "" {
			return nil, fmt.Errorf("invalid unit %s: command is required and JSON must match the schema (%v)", name, err)
		}
		if unit.Workdir != "" && !filepath.IsAbs(unit.Workdir) {
			unit.Workdir = filepath.Join(workspace, unit.Workdir)
		}
		unit.Workdir, err = t.shell.exec.prepareRun(unit.Command, unit.Workdir)
		if err != nil {
			return nil, fmt.Errorf("unit %s: %w", name, err)
		}
		switch unit.Type {
		case "service":
		case "timer":
			if unit.Interval < 5 || unit.Interval > 604800 {
				return nil, fmt.Errorf("unit %s: timer interval_seconds must be between 5 and 604800", name)
			}
		case "path":
			if unit.Watch == "" {
				return nil, fmt.Errorf("unit %s: path watch is required", name)
			}
			unit.Watch, err = validatePathWithAllowPaths(unit.Watch, workspace, true, nil)
			if err != nil {
				return nil, fmt.Errorf("unit %s: %w", name, err)
			}
			unit.Stamp = unitFileStamp(unit.Watch)
		default:
			return nil, fmt.Errorf("unit %s: type must be service, timer or path", name)
		}
		units = append(units, unit)
	}
	return units, nil
}

func (d *DurableShellJobs) unitsResult(units []residentUnit, removed []string) *ToolResult {
	type item struct {
		Name   string `json:"name"`
		Type   string `json:"type"`
		Status string `json:"status"`
		JobID  string `json:"job_id,omitempty"`
		Error  string `json:"error,omitempty"`
	}
	out := make([]item, 0, len(units))
	for _, unit := range units {
		i := item{Name: unit.Name, Type: unit.Type, Status: "waiting"}
		if job, err := d.load(unit.LastJob); err == nil {
			i.Status, i.JobID, i.Error = job.Status, job.ID, job.Error
		}
		out = append(out, i)
	}
	return shellJobsResult(map[string]any{"units": out, "removed": removed})
}

func (d *DurableShellJobs) superviseUnits(ctx context.Context) {
	files, _ := filepath.Glob(filepath.Join(d.root, "units-*.json"))
	if len(files) == 0 {
		return
	}
	d.unitsMu.Lock()
	defer d.unitsMu.Unlock()
	for _, file := range files {
		group, err := readResidentUnits(file)
		if err != nil || ctx.Err() != nil {
			continue
		}
		reg := d.registry(group.Agent, group.Workspace)
		if reg == nil {
			continue
		}
		tool, _ := reg.Get(ShellToolName)
		shell, ok := tool.(*ShellTool)
		if !ok || !shell.exec.allowsChannel(group.Origin.Channel) {
			continue
		}
		unitCtx := WithToolSessionContext(ctx, group.Agent, group.SessionKey, group.Scope)
		changed := false
		for i := range group.Units {
			unit := &group.Units[i]
			now := time.Now()
			if job, err := d.load(unit.LastJob); err == nil && job.Status == "running" {
				continue
			}
			stamp := unit.Stamp
			delay, limit := 5*time.Second, defaultShellBgTimeout
			switch unit.Type {
			case "service":
				limit = 0
			case "timer":
				delay = time.Duration(unit.Interval) * time.Second
			case "path":
				stamp = unitFileStamp(unit.Watch)
				if stamp == unit.Stamp {
					continue
				}
			}
			if now.Sub(unit.LastStart) < delay {
				continue
			}
			unit.LastStart = now
			changed = true
			cwd, err := shell.exec.prepareRun(unit.Command, unit.Workdir)
			if err == nil {
				var id string
				id, _, err = d.launch(unitCtx, shell, group.Origin, unit.Command, cwd, limit, unit.Name, "")
				if err == nil {
					unit.LastJob, unit.Stamp = id, stamp
				}
			}
			if err != nil {
				logger.WarnCF("tool", "Resident program could not start", map[string]any{"unit": unit.Name, "error": err.Error()})
			}
		}
		if changed {
			if err := saveResidentUnits(file, group); err != nil {
				logger.ErrorCF("tool", "Could not persist resident program status", map[string]any{"path": file, "error": err.Error()})
			}
		}
	}
}

func unitFileStamp(path string) string {
	info, err := os.Stat(path)
	if err != nil {
		return "missing"
	}
	return fmt.Sprintf("%d:%d", info.ModTime().UnixNano(), info.Size())
}

func readResidentUnits(path string) (units residentUnits, err error) {
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &units)
	}
	return units, err
}

func saveResidentUnits(path string, units residentUnits) error {
	data, err := json.Marshal(units)
	if err != nil {
		return err
	}
	return writeJobFile(path, data)
}
