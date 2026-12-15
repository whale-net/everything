package release

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

// PlanFirmware is one FIRMWARE target in the resolved plan.
type PlanFirmware struct {
	App            string `json:"app"`
	Kind           string `json:"kind"`
	Version        string `json:"version"`
	BuildNumber    uint32 `json:"build_number"`
	HardwareTarget string `json:"hardware_target,omitempty"`
	Dev            bool   `json:"dev,omitempty"`
}

const planFirmwareKind = "FIRMWARE"

// planFirmware derives and checks each FIRMWARE target's build number.
func (a *Activities) planFirmware(ctx context.Context, targets []ReleaseTarget, versions map[string]string) ([]PlanFirmware, error) {
	now := a.Now
	if now == nil {
		now = time.Now
	}
	var out []PlanFirmware
	for _, t := range targets {
		if t.Kind != repository.ArtifactKindFirmware {
			continue
		}
		version := versions[t.key()]
		n, err := FirmwareBuildNumber(t.OwnerFullName, version, t.Dev, now)
		if err != nil {
			return nil, fmt.Errorf("resolve plan: %w", err)
		}
		if !t.Dev {
			if err := a.checkFirmwareMaximum(ctx, t.OwnerFullName, version, t.ReleaseRunID, n); err != nil {
				return nil, err
			}
		}
		out = append(out, PlanFirmware{App: t.OwnerFullName, Kind: planFirmwareKind, Version: version, BuildNumber: n, HardwareTarget: t.HardwareTarget, Dev: t.Dev})
	}
	return out, nil
}

// checkFirmwareMaximum fails a prod number at or below the highest recorded
// (firmware_provenance) or planned (prod release_run plans) number, except
// a re-plan by the unpublished run (runID) holding exactly that number.
func (a *Activities) checkFirmwareMaximum(ctx context.Context, app, version, runID string, derived uint32) error {
	var maxN int64 = -1
	published := false
	holders := map[string]bool{}

	fw, err := a.Registry.Apps().GetAppByFullName(ctx, app)
	if err != nil {
		return fmt.Errorf("resolve plan: look up app %q: %w", app, err)
	}
	var cursor int64
	for {
		page, err := a.Registry.Artifacts().ListFirmwareProvenanceAfterBuild(ctx, fw.AppID, cursor, 500)
		if err != nil {
			return fmt.Errorf("resolve plan: list firmware provenance for %q: %w", app, err)
		}
		if len(page) == 0 {
			break
		}
		cursor = page[len(page)-1].BuildNumber
		if cursor > maxN {
			maxN, published = cursor, true
			holders = map[string]bool{}
		}
	}

	runs, err := a.Registry.ReleaseRuns().ListReleaseRunsByTarget(ctx, app)
	if err != nil {
		return fmt.Errorf("resolve plan: list release runs for %q: %w", app, err)
	}
	for _, r := range runs {
		for _, f := range planFirmwareOf(r.ResolvedPlan) {
			if f.App != app || f.Dev || int64(f.BuildNumber) < maxN {
				continue
			}
			if int64(f.BuildNumber) > maxN {
				maxN, published = int64(f.BuildNumber), false
				holders = map[string]bool{}
			}
			holders[r.ReleaseRunID] = true
		}
	}

	if maxN < 0 || int64(derived) > maxN {
		return nil
	}
	if int64(derived) == maxN && !published && runID != "" && holders[runID] {
		return nil // re-run of the run holding N
	}
	return fmt.Errorf("resolve plan: firmware app %q version %q: build number %d does not exceed the recorded maximum %d (build numbers must strictly increase); pick a version whose number exceeds %d, or re-run the run holding %d", app, version, derived, maxN, maxN, maxN)
}

// planFirmwareOf reads the firmware list out of a stored resolved plan.
func planFirmwareOf(raw []byte) []PlanFirmware {
	if len(raw) == 0 {
		return nil
	}
	var p struct {
		Firmware []PlanFirmware `json:"firmware"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return nil
	}
	return p.Firmware
}

// embedFirmware adds the firmware list to the plan JSON and strips firmware
// apps from the CLI's image matrix and app list.
func embedFirmware(raw []byte, fw []PlanFirmware) ([]byte, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("embed firmware: %w", err)
	}
	names := map[string]bool{}
	for _, f := range fw {
		names[f.App] = true
	}
	if b, ok := doc["apps"]; ok {
		var apps []string
		if err := json.Unmarshal(b, &apps); err == nil {
			kept := []string{}
			for _, n := range apps {
				if !names[n] {
					kept = append(kept, n)
				}
			}
			doc["apps"], _ = json.Marshal(kept)
		}
	}
	if b, ok := doc["matrix"]; ok {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(b, &m); err == nil {
			var inc []map[string]string
			if err := json.Unmarshal(m["include"], &inc); err == nil {
				kept := []map[string]string{}
				for _, e := range inc {
					if !names[e["domain"]+"-"+e["app"]] {
						kept = append(kept, e)
					}
				}
				m["include"], _ = json.Marshal(kept)
				doc["matrix"], _ = json.Marshal(m)
			}
		}
	}
	fb, err := json.Marshal(fw)
	if err != nil {
		return nil, err
	}
	doc["firmware"] = fb
	return json.Marshal(doc)
}

