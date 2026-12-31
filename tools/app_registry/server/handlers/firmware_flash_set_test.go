package handlers

import (
	"strings"
	"testing"
	"time"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/server/auth"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
	"google.golang.org/grpc/codes"
)

func flashSetPartsFixture() []*pb.FirmwareFlashPart {
	digest := func(c string) string { return strings.Repeat(c, 64) }
	return []*pb.FirmwareFlashPart{
		{Name: "bootloader", Offset: 0x1000, Size: 0x7000, Sha256: digest("b"), StorageKey: "blobs/sha256/" + digest("b")},
		{Name: "partitions", Offset: 0x8000, Size: 0x1000, Sha256: digest("p"), StorageKey: "blobs/sha256/" + digest("p")},
		{Name: "otadata", Offset: 0xe000, Size: 0x2000, Sha256: digest("a"), StorageKey: "blobs/sha256/" + digest("a")},
		{Name: "app", Offset: 0x10000, Size: 0x100000, Sha256: digest("f"), StorageKey: "blobs/sha256/" + digest("f")},
	}
}

func cloneFlashParts(in []*pb.FirmwareFlashPart) []*pb.FirmwareFlashPart {
	out := make([]*pb.FirmwareFlashPart, 0, len(in))
	for _, p := range in {
		if p == nil {
			out = append(out, nil)
			continue
		}
		cp := *p
		out = append(out, &cp)
	}
	return out
}

func flashSetPartsWithout(parts []*pb.FirmwareFlashPart, name string) []*pb.FirmwareFlashPart {
	out := make([]*pb.FirmwareFlashPart, 0, len(parts))
	for _, p := range parts {
		if p != nil && p.Name == name {
			continue
		}
		out = append(out, p)
	}
	return out
}

func fwFlashSetReq(build int64, sha string) *pb.RecordFirmwareArtifactRequest {
	req := fwReq(build, sha)
	req.Chip = "esp32"
	req.FlashSize = "4MB"
	req.FlashParts = cloneFlashParts(flashSetPartsFixture())
	return req
}

func flashPartByName(t *testing.T, parts []*pb.FirmwareFlashPart, name string) *pb.FirmwareFlashPart {
	t.Helper()
	for _, p := range parts {
		if p.GetName() == name {
			return p
		}
	}
	t.Fatalf("flash set is missing part %q", name)
	return nil
}

func TestRecordFirmwareArtifact_FlashSetComplete(t *testing.T) {
	srv := newFirmwareServer(t)
	ctx := ctxWithRoles(auth.RoleFirmwarePublisher)

	resp, err := srv.RecordFirmwareArtifact(ctx, fwFlashSetReq(7, "aa"))
	if err != nil {
		t.Fatalf("record complete flash set: %v", err)
	}
	if resp.AlreadyRecorded {
		t.Fatal("first record reported already_recorded")
	}
	artifactID := resp.GetArtifact().GetArtifactId()

	got, err := srv.GetFirmwareArtifact(authedCtx(), &pb.GetFirmwareArtifactRequest{
		Key: &pb.GetFirmwareArtifactRequest_Build{Build: &pb.FirmwareBuildKey{Owner: "leaflab/fw", BuildNumber: 7}},
	})
	if err != nil {
		t.Fatalf("get recorded flash set: %v", err)
	}
	fw := got.GetFirmware()
	if fw.GetChip() != "esp32" || fw.GetFlashSize() != "4MB" {
		t.Fatalf("chip/flash_size = %q/%q, want esp32/4MB", fw.GetChip(), fw.GetFlashSize())
	}
	if len(fw.GetFlashParts()) != 4 {
		t.Fatalf("got %d flash parts, want 4", len(fw.GetFlashParts()))
	}
	for _, want := range flashSetPartsFixture() {
		part := flashPartByName(t, fw.GetFlashParts(), want.Name)
		if part.Offset != want.Offset || part.Size != want.Size || part.Sha256 != want.Sha256 || part.StorageKey != want.StorageKey {
			t.Errorf("part %s = %+v, want %+v", want.Name, part, want)
		}
	}

	// Re-recording the identical set, even in another order, is a no-op.
	replayReq := fwFlashSetReq(7, "aa")
	for i, j := 0, len(replayReq.FlashParts)-1; i < j; i, j = i+1, j-1 {
		replayReq.FlashParts[i], replayReq.FlashParts[j] = replayReq.FlashParts[j], replayReq.FlashParts[i]
	}
	again, err := srv.RecordFirmwareArtifact(ctx, replayReq)
	if err != nil {
		t.Fatalf("replay identical flash set: %v", err)
	}
	if !again.AlreadyRecorded || again.GetArtifact().GetArtifactId() != artifactID {
		t.Fatalf("replay = already_recorded=%v artifact=%q, want already_recorded=true artifact=%q",
			again.AlreadyRecorded, again.GetArtifact().GetArtifactId(), artifactID)
	}
	stored, err := srv.repo.Artifacts().ListFirmwareFlashParts(authedCtx(), artifactID)
	if err != nil || len(stored) != 4 {
		t.Fatalf("stored parts after replay = %d, %v; want 4", len(stored), err)
	}
}

func TestRecordFirmwareArtifact_FlashSetRejectsIncompleteSet(t *testing.T) {
	cases := []struct {
		name       string
		mutate     func(*pb.RecordFirmwareArtifactRequest)
		wantSubstr string
	}{
		{
			name:       "missing chip",
			mutate:     func(r *pb.RecordFirmwareArtifactRequest) { r.Chip = "" },
			wantSubstr: "chip",
		},
		{
			name:       "missing flash_size",
			mutate:     func(r *pb.RecordFirmwareArtifactRequest) { r.FlashSize = "" },
			wantSubstr: "flash_size",
		},
		{
			name:       "no flash_parts",
			mutate:     func(r *pb.RecordFirmwareArtifactRequest) { r.FlashParts = nil },
			wantSubstr: "flash_parts",
		},
		{
			name: "missing bootloader",
			mutate: func(r *pb.RecordFirmwareArtifactRequest) {
				r.FlashParts = flashSetPartsWithout(r.FlashParts, "bootloader")
			},
			wantSubstr: `"bootloader"`,
		},
		{
			name: "missing partitions",
			mutate: func(r *pb.RecordFirmwareArtifactRequest) {
				r.FlashParts = flashSetPartsWithout(r.FlashParts, "partitions")
			},
			wantSubstr: `"partitions"`,
		},
		{
			name: "missing otadata",
			mutate: func(r *pb.RecordFirmwareArtifactRequest) {
				r.FlashParts = flashSetPartsWithout(r.FlashParts, "otadata")
			},
			wantSubstr: `"otadata"`,
		},
		{
			name: "missing app",
			mutate: func(r *pb.RecordFirmwareArtifactRequest) {
				r.FlashParts = flashSetPartsWithout(r.FlashParts, "app")
			},
			wantSubstr: `"app"`,
		},
		{
			name: "unknown part",
			mutate: func(r *pb.RecordFirmwareArtifactRequest) {
				r.FlashParts = append(r.FlashParts, &pb.FirmwareFlashPart{
					Name: "identity", Offset: 0x3d0000, Size: 0x20000, Sha256: strings.Repeat("c", 64), StorageKey: "blobs/sha256/id",
				})
			},
			wantSubstr: `"identity"`,
		},
		{
			name: "duplicate part",
			mutate: func(r *pb.RecordFirmwareArtifactRequest) {
				r.FlashParts = append(r.FlashParts, cloneFlashParts(r.FlashParts[:1])...)
			},
			wantSubstr: `duplicate flash part "bootloader"`,
		},
		{
			name: "nil part",
			mutate: func(r *pb.RecordFirmwareArtifactRequest) {
				r.FlashParts = append(r.FlashParts, nil)
			},
			wantSubstr: "empty",
		},
		{
			name: "negative offset",
			mutate: func(r *pb.RecordFirmwareArtifactRequest) {
				r.FlashParts[0].Offset = -1
			},
			wantSubstr: "offset",
		},
		{
			name: "non-positive size",
			mutate: func(r *pb.RecordFirmwareArtifactRequest) {
				r.FlashParts[0].Size = 0
			},
			wantSubstr: "size",
		},
		{
			name: "missing sha256",
			mutate: func(r *pb.RecordFirmwareArtifactRequest) {
				r.FlashParts[0].Sha256 = ""
			},
			wantSubstr: "sha256",
		},
		{
			name: "missing storage_key",
			mutate: func(r *pb.RecordFirmwareArtifactRequest) {
				r.FlashParts[0].StorageKey = ""
			},
			wantSubstr: "storage_key",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newFirmwareServer(t)
			req := fwFlashSetReq(7, "aa")
			tc.mutate(req)
			_, err := srv.RecordFirmwareArtifact(ctxWithRoles(auth.RoleFirmwarePublisher), req)
			requireCode(t, err, codes.InvalidArgument, "RecordFirmwareArtifact")
			if m := err.Error(); !strings.Contains(m, "7") || (tc.wantSubstr != "" && !strings.Contains(m, tc.wantSubstr)) {
				t.Fatalf("error %q should mention build 7 and %q", m, tc.wantSubstr)
			}
			arts, _, _ := srv.repo.Artifacts().ListArtifacts(authedCtx(), repository.ArtifactListFilter{}, 100, "")
			if len(arts) != 0 {
				t.Fatalf("rejected set recorded %d artifacts, want 0", len(arts))
			}
		})
	}
}

func TestRecordFirmwareArtifact_FlashSetReRecordConflicts(t *testing.T) {
	srv := newFirmwareServer(t)
	ctx := ctxWithRoles(auth.RoleFirmwarePublisher)
	first, err := srv.RecordFirmwareArtifact(ctx, fwFlashSetReq(7, "aa"))
	if err != nil {
		t.Fatal(err)
	}
	artifactID := first.GetArtifact().GetArtifactId()

	cases := []struct {
		name   string
		mutate func(*pb.RecordFirmwareArtifactRequest)
	}{
		{"different offset", func(r *pb.RecordFirmwareArtifactRequest) { r.FlashParts[0].Offset++ }},
		{"different size", func(r *pb.RecordFirmwareArtifactRequest) { r.FlashParts[0].Size++ }},
		{"different sha256", func(r *pb.RecordFirmwareArtifactRequest) { r.FlashParts[0].Sha256 = strings.Repeat("0", 64) }},
		{"different storage_key", func(r *pb.RecordFirmwareArtifactRequest) { r.FlashParts[0].StorageKey += "-other" }},
		{"different chip", func(r *pb.RecordFirmwareArtifactRequest) { r.Chip = "esp32s3" }},
		{"different flash_size", func(r *pb.RecordFirmwareArtifactRequest) { r.FlashSize = "8MB" }},
		{"omitted flash set", func(r *pb.RecordFirmwareArtifactRequest) {
			r.Chip, r.FlashSize, r.FlashParts = "", "", nil
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := fwFlashSetReq(7, "aa")
			tc.mutate(req)
			_, err := srv.RecordFirmwareArtifact(ctx, req)
			requireCode(t, err, codes.AlreadyExists, "RecordFirmwareArtifact")
			if m := err.Error(); !strings.Contains(m, "build 7") || !strings.Contains(m, "flash set") {
				t.Fatalf("error %q should name build 7 and the flash set", m)
			}
			stored, lerr := srv.repo.Artifacts().ListFirmwareFlashParts(authedCtx(), artifactID)
			if lerr != nil || len(stored) != 4 {
				t.Fatalf("stored parts = %d, %v; want original 4", len(stored), lerr)
			}
			for _, want := range flashSetPartsFixture() {
				var found *repository.FirmwareFlashPart
				for i := range stored {
					if stored[i].Name == want.Name {
						found = &stored[i]
					}
				}
				if found == nil || found.Offset != want.Offset || found.Size != want.Size || found.SHA256 != want.Sha256 || found.StorageKey != want.StorageKey {
					t.Fatalf("stored part %s changed: %+v", want.Name, found)
				}
			}
		})
	}
}

func TestRecordFirmwareArtifact_WithoutFlashSetUnchanged(t *testing.T) {
	srv := newFirmwareServer(t)
	ctx := ctxWithRoles(auth.RoleFirmwarePublisher)

	first, err := srv.RecordFirmwareArtifact(ctx, fwReq(3, "aa"))
	if err != nil {
		t.Fatalf("record without flash set: %v", err)
	}
	if first.AlreadyRecorded {
		t.Fatal("first record reported already_recorded")
	}
	artifactID := first.GetArtifact().GetArtifactId()

	got, err := srv.GetFirmwareArtifact(authedCtx(), &pb.GetFirmwareArtifactRequest{
		Key: &pb.GetFirmwareArtifactRequest_Build{Build: &pb.FirmwareBuildKey{Owner: "leaflab/fw", BuildNumber: 3}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if fw := got.GetFirmware(); fw.GetChip() != "" || fw.GetFlashSize() != "" || len(fw.GetFlashParts()) != 0 {
		t.Fatalf("record without set carries flash-set fields: %+v", fw)
	}

	again, err := srv.RecordFirmwareArtifact(ctx, fwReq(3, "aa"))
	if err != nil || !again.AlreadyRecorded || again.GetArtifact().GetArtifactId() != artifactID {
		t.Fatalf("replay without set = %+v, %v; want already_recorded", again, err)
	}

	// Adding a flash set by re-recording an existing record is refused; the
	// old CLI's record-only path stays untouched.
	_, err = srv.RecordFirmwareArtifact(ctx, fwFlashSetReq(3, "aa"))
	requireCode(t, err, codes.AlreadyExists, "RecordFirmwareArtifact")
	stored, err := srv.repo.Artifacts().ListFirmwareFlashParts(authedCtx(), artifactID)
	if err != nil || len(stored) != 0 {
		t.Fatalf("flash parts after refused re-record = %d, %v; want 0", len(stored), err)
	}
}

func newFlashSetDownloadServer(t *testing.T, bucket string) (*ArtifactServer, string) {
	t.Helper()
	srv := newFirmwareServer(t)
	resp, err := srv.RecordFirmwareArtifact(ctxWithRoles(auth.RoleFirmwarePublisher), fwFlashSetReq(7, "aa"))
	if err != nil {
		t.Fatal(err)
	}
	WithReleaseToolsS3(bucket, "https://s3.example.com/", "us-east-1", "ak", "sk")(srv)
	return srv, resp.GetArtifact().GetArtifactId()
}

func TestDownloadFirmware_FlashPart(t *testing.T) {
	srv, artifactID := newFlashSetDownloadServer(t, "blobs")
	app := flashPartByName(t, flashSetPartsFixture(), "app")
	partName := "app"
	resp, err := srv.DownloadFirmware(authedCtx(), &pb.DownloadFirmwareRequest{ArtifactId: artifactID, PartName: &partName})
	if err != nil {
		t.Fatalf("download flash part: %v", err)
	}
	assertPresignedURL(t, "url", resp.Url, "blobs.s3.example.com", "/"+app.StorageKey)
	if resp.Sha256 != app.Sha256 || resp.SizeBytes != app.Size {
		t.Fatalf("sha/size = %q/%d, want %q/%d", resp.Sha256, resp.SizeBytes, app.Sha256, app.Size)
	}
	if got := resp.ExpiresAt - time.Now().Unix(); got < 14*60 || got > 15*60 {
		t.Fatalf("expires in %ds, want ~15m", got)
	}

	// Absent or empty part_name keeps today's signed-image download.
	for _, req := range []*pb.DownloadFirmwareRequest{
		{ArtifactId: artifactID},
		{ArtifactId: artifactID, PartName: new(string)},
	} {
		image, err := srv.DownloadFirmware(authedCtx(), req)
		if err != nil {
			t.Fatalf("download signed image: %v", err)
		}
		assertPresignedURL(t, "url", image.Url, "blobs.s3.example.com", "/blobs/sha256/aa")
		if image.Sha256 != "aa" || image.SizeBytes != 100 {
			t.Fatalf("image sha/size = %q/%d, want aa/100", image.Sha256, image.SizeBytes)
		}
	}

	// Each named part presigns its own storage key.
	boot := flashPartByName(t, flashSetPartsFixture(), "bootloader")
	bootName := "bootloader"
	bootResp, err := srv.DownloadFirmware(authedCtx(), &pb.DownloadFirmwareRequest{ArtifactId: artifactID, PartName: &bootName})
	if err != nil {
		t.Fatal(err)
	}
	assertPresignedURL(t, "url", bootResp.Url, "blobs.s3.example.com", "/"+boot.StorageKey)
	if bootResp.Sha256 != boot.Sha256 || bootResp.SizeBytes != boot.Size {
		t.Fatalf("bootloader sha/size = %q/%d, want %q/%d", bootResp.Sha256, bootResp.SizeBytes, boot.Sha256, boot.Size)
	}
}

func TestDownloadFirmware_FlashPartErrors(t *testing.T) {
	t.Run("unknown part", func(t *testing.T) {
		srv, artifactID := newFlashSetDownloadServer(t, "blobs")
		bogus := "identity"
		_, err := srv.DownloadFirmware(authedCtx(), &pb.DownloadFirmwareRequest{ArtifactId: artifactID, PartName: &bogus})
		requireCode(t, err, codes.NotFound, "DownloadFirmware")
		if m := err.Error(); !strings.Contains(m, bogus) || !strings.Contains(m, artifactID) {
			t.Fatalf("error %q should name part %q and artifact %q", m, bogus, artifactID)
		}
	})

	t.Run("record without flash set", func(t *testing.T) {
		srv := newFirmwareServer(t)
		recordFw(t, srv, 5, "aa")
		WithReleaseToolsS3("blobs", "https://s3.example.com/", "us-east-1", "ak", "sk")(srv)
		arts, _, err := srv.repo.Artifacts().ListArtifacts(authedCtx(), repository.ArtifactListFilter{}, 100, "")
		if err != nil || len(arts) != 1 {
			t.Fatalf("list artifacts = %d, %v", len(arts), err)
		}
		name := "app"
		_, err = srv.DownloadFirmware(authedCtx(), &pb.DownloadFirmwareRequest{ArtifactId: arts[0].ArtifactID, PartName: &name})
		requireCode(t, err, codes.NotFound, "DownloadFirmware")
	})

	t.Run("bucket mismatch", func(t *testing.T) {
		srv, artifactID := newFlashSetDownloadServer(t, "other")
		name := "app"
		_, err := srv.DownloadFirmware(authedCtx(), &pb.DownloadFirmwareRequest{ArtifactId: artifactID, PartName: &name})
		requireCode(t, err, codes.FailedPrecondition, "DownloadFirmware")
	})

	t.Run("no bucket configured", func(t *testing.T) {
		srv := newFirmwareServer(t)
		resp, err := srv.RecordFirmwareArtifact(ctxWithRoles(auth.RoleFirmwarePublisher), fwFlashSetReq(7, "aa"))
		if err != nil {
			t.Fatal(err)
		}
		name := "app"
		_, err = srv.DownloadFirmware(authedCtx(), &pb.DownloadFirmwareRequest{ArtifactId: resp.GetArtifact().GetArtifactId(), PartName: &name})
		requireCode(t, err, codes.FailedPrecondition, "DownloadFirmware")
	})
}
