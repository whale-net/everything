package main

import (
	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

// firmwareAppSet returns the full names of apps whose AppType is firmware.
func firmwareAppSet(apps []*pb.App) map[string]bool {
	set := map[string]bool{}
	for _, a := range apps {
		if a.GetAppType() == "firmware" {
			set[a.GetFullName()] = true
		}
	}
	return set
}

// applyReleaseChannel sets Dev on firmware-app targets when dev is true and
// reports whether any firmware target is in scope. Chart and non-firmware
// targets are never marked dev.
func applyReleaseChannel(targets []*pb.ReleaseTargetInput, firmware map[string]bool, dev bool) bool {
	inScope := false
	for _, t := range targets {
		if t.GetKind() == pb.ArtifactKind_ARTIFACT_KIND_CHART || !firmware[t.GetOwnerFullName()] {
			continue
		}
		inScope = true
		if dev {
			t.Dev = true
		}
	}
	return inScope
}
