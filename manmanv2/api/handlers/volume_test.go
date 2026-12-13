package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	hostrmq "github.com/whale-net/everything/manmanv2/host/rmq"
	"github.com/whale-net/everything/manmanv2/models"
	pb "github.com/whale-net/everything/manmanv2/protos"
)

// fakeGameConfigVolumeRepo stores volumes in memory keyed by id.
type fakeGameConfigVolumeRepo struct {
	volumes map[int64]*manman.GameConfigVolume
}

func (f *fakeGameConfigVolumeRepo) Create(ctx context.Context, v *manman.GameConfigVolume) (*manman.GameConfigVolume, error) {
	f.volumes[v.VolumeID] = v
	return v, nil
}

func (f *fakeGameConfigVolumeRepo) Get(ctx context.Context, id int64) (*manman.GameConfigVolume, error) {
	v, ok := f.volumes[id]
	if !ok {
		return nil, fmt.Errorf("volume %d not found", id)
	}
	cp := *v
	return &cp, nil
}

func (f *fakeGameConfigVolumeRepo) ListByGameConfig(ctx context.Context, configID int64) ([]*manman.GameConfigVolume, error) {
	return nil, nil
}

func (f *fakeGameConfigVolumeRepo) Update(ctx context.Context, v *manman.GameConfigVolume) error {
	cp := *v
	f.volumes[v.VolumeID] = &cp
	return nil
}

func (f *fakeGameConfigVolumeRepo) Delete(ctx context.Context, id int64) error {
	delete(f.volumes, id)
	return nil
}

func TestUpdateGameConfigVolumePreservesVolumeType(t *testing.T) {
	tests := []struct {
		name    string
		reqType string
		want    string
	}{
		{name: "omitted type keeps stored named", reqType: "", want: "named"},
		{name: "same type keeps named", reqType: "named", want: "named"},
		{name: "explicit change to bind", reqType: "bind", want: "bind"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeGameConfigVolumeRepo{volumes: map[int64]*manman.GameConfigVolume{
				5: {VolumeID: 5, ConfigID: 1, Name: "cfg", ContainerPath: "/cfg", VolumeType: "named"},
			}}
			h := NewGameConfigVolumeHandler(repo)
			resp, err := h.UpdateGameConfigVolume(context.Background(), &pb.UpdateGameConfigVolumeRequest{
				VolumeId:      5,
				Name:          "cfg2",
				ContainerPath: "/cfg",
				ReadOnly:      true,
				VolumeType:    tt.reqType,
			})
			if err != nil {
				t.Fatalf("update: %v", err)
			}
			if got := repo.volumes[5].VolumeType; got != tt.want {
				t.Errorf("stored volume_type = %q, want %q", got, tt.want)
			}
			if got := resp.Volume.VolumeType; got != tt.want {
				t.Errorf("response volume_type = %q, want %q", got, tt.want)
			}
			if repo.volumes[5].Name != "cfg2" || !repo.volumes[5].ReadOnly {
				t.Errorf("other fields not applied: %+v", repo.volumes[5])
			}
		})
	}
}

func TestBuildStartSessionCommandReadOnlyVolumeWire(t *testing.T) {
	session := &manman.Session{SessionID: 7, SGCID: 100}
	sgc := &manman.ServerGameConfig{SGCID: 100, ServerID: 1}
	gc := &manman.GameConfig{ConfigID: 1}
	volumes := []*manman.GameConfigVolume{
		{Name: "ro", ContainerPath: "/ro", VolumeType: "named", ReadOnly: true},
		{Name: "rw", ContainerPath: "/rw", VolumeType: "bind"},
	}

	cmd := buildStartSessionCommand(session, sgc, gc, false, volumes, nil)
	data, err := json.Marshal(cmd)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	// The sender must emit string option values, the host's map[string]string shape.
	var strict struct {
		GameConfig struct {
			Volumes []struct {
				Name    string            `json:"name"`
				Options map[string]string `json:"options"`
			} `json:"volumes"`
		} `json:"game_config"`
	}
	if err := json.Unmarshal(data, &strict); err != nil {
		t.Fatalf("options are not a string map: %v (%s)", err, data)
	}
	if got := strict.GameConfig.Volumes[0].Options["read_only"]; got != "true" {
		t.Errorf("read-only volume options[read_only] = %q, want \"true\"", got)
	}
	if strict.GameConfig.Volumes[1].Options != nil {
		t.Errorf("writable volume options = %v, want none", strict.GameConfig.Volumes[1].Options)
	}

	var hostCmd hostrmq.StartSessionCommand
	if err := json.Unmarshal(data, &hostCmd); err != nil {
		t.Fatalf("host decode: %v", err)
	}
	if got := hostCmd.GameConfig.Volumes[0].Options["read_only"]; got != "true" {
		t.Errorf("host-decoded read_only = %q, want \"true\"", got)
	}
}
