package main

import (
	"context"
	"testing"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"google.golang.org/grpc"
)

// fakeUpdateVolumeAPIClient records the last UpdateGameConfigVolume request.
type fakeUpdateVolumeAPIClient struct {
	manmanpb.ManManAPIClient
	last *manmanpb.UpdateGameConfigVolumeRequest
}

func (f *fakeUpdateVolumeAPIClient) UpdateGameConfigVolume(ctx context.Context, in *manmanpb.UpdateGameConfigVolumeRequest, opts ...grpc.CallOption) (*manmanpb.UpdateGameConfigVolumeResponse, error) {
	f.last = in
	return &manmanpb.UpdateGameConfigVolumeResponse{Volume: &manmanpb.GameConfigVolume{VolumeId: in.VolumeId, VolumeType: in.VolumeType}}, nil
}

func TestControlClientUpdateGameConfigVolumeCarriesVolumeType(t *testing.T) {
	api := &fakeUpdateVolumeAPIClient{}
	c := &ControlClient{api: api}
	if _, err := c.UpdateGameConfigVolume(context.Background(), 9, "cfg", "desc", "/cfg", "sub", "named", true); err != nil {
		t.Fatalf("update: %v", err)
	}
	if api.last == nil {
		t.Fatal("UpdateGameConfigVolume RPC not called")
	}
	if api.last.VolumeType != "named" {
		t.Errorf("request volume_type = %q, want \"named\"", api.last.VolumeType)
	}
	if !api.last.ReadOnly || api.last.VolumeId != 9 || api.last.HostSubpath != "sub" {
		t.Errorf("request fields not carried: %+v", api.last)
	}
}
