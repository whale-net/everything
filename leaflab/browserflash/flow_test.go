package browserflash

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func flowPart(name string, offset int64, data []byte) (ReleasePart, []byte) {
	sum := sha256.Sum256(data)
	return ReleasePart{
		Name:   name,
		Offset: offset,
		Size:   int64(len(data)),
		SHA256: hex.EncodeToString(sum[:]),
	}, data
}

func flowReleasePreview() (ReleasePreview, map[string][]byte) {
	parts := make([]ReleasePart, 0, len(requiredFlashPartNames))
	bytesByPart := map[string][]byte{}
	for i, name := range requiredFlashPartNames {
		data := []byte(fmt.Sprintf("%s-payload", name))
		p, d := flowPart(name, int64(i)*0x10000, data)
		parts = append(parts, p)
		bytesByPart[name] = d
	}
	return ReleasePreview{
		BuildNumber: 42,
		ReleaseID:   9,
		Parts:       parts,
	}, bytesByPart
}

type flowPartFetcher struct {
	releaseID int64
	partName  string
	data      map[string][]byte
	err       error
	calls     int
}

func (f *flowPartFetcher) FetchPart(_ context.Context, releaseID int64, partName string) ([]byte, error) {
	f.calls++
	f.releaseID = releaseID
	f.partName = partName
	if f.err != nil {
		return nil, f.err
	}
	return f.data[partName], nil
}

func TestBrowserSupportGuidance(t *testing.T) {
	yes := BrowserSupport(true)
	if !yes.Supported {
		t.Fatal("BrowserSupport(true).Supported = false, want true")
	}

	no := BrowserSupport(false)
	if no.Supported {
		t.Fatal("BrowserSupport(false).Supported = true, want false")
	}
	for _, want := range []string{"Chrome", "Edge", "desktop"} {
		if !strings.Contains(no.Message, want) {
			t.Errorf("guidance %q does not name %q", no.Message, want)
		}
	}
}

func TestPortRemediesCoverDriverPermissionAndUse(t *testing.T) {
	remedies := PortRemedies()
	seen := map[string]string{}
	for _, r := range remedies {
		seen[r.Title] = r.Text
		if strings.TrimSpace(r.Text) == "" {
			t.Errorf("remedy %q has no text", r.Title)
		}
	}
	for _, title := range []string{"USB serial driver", "Port permission", "Port in use"} {
		if _, ok := seen[title]; !ok {
			t.Errorf("missing remedy %q; got titles %v", title, seen)
		}
	}
	var urls []string
	for _, r := range remedies {
		for _, l := range r.Links {
			urls = append(urls, l.URL)
		}
	}
	for _, host := range []string{"silabs.com", "wch-ic.com"} {
		if !strings.Contains(strings.Join(urls, " "), host) {
			t.Errorf("no driver download link for %s; got %v", host, urls)
		}
	}
}

func TestPreviewReleaseShowsBuildOrRefusal(t *testing.T) {
	preview, _ := flowReleasePreview()

	t.Run("ready", func(t *testing.T) {
		got := PreviewRelease(preview)
		if !got.Ready {
			t.Fatalf("PreviewRelease ready = false: %+v", got)
		}
		if got.BuildNumber != 42 || got.ReleaseID != 9 {
			t.Fatalf("build/release = %d/%d, want 42/9", got.BuildNumber, got.ReleaseID)
		}
		if len(got.Parts) != len(requiredFlashPartNames) {
			t.Fatalf("parts = %d, want %d", len(got.Parts), len(requiredFlashPartNames))
		}
		if !strings.Contains(got.Message, "42") {
			t.Errorf("message %q does not name build 42", got.Message)
		}
	})

	t.Run("no complete release", func(t *testing.T) {
		p := preview
		p.RefusalReason = RefusalNoCompleteRelease
		got := PreviewRelease(p)
		if got.Ready {
			t.Fatal("refusal reported ready")
		}
		if got.Reason != RefusalNoCompleteRelease {
			t.Errorf("reason = %q, want %q", got.Reason, RefusalNoCompleteRelease)
		}
		if got.Message == "" {
			t.Error("refusal has no explanation message")
		}
	})

	t.Run("incompatible chip", func(t *testing.T) {
		p := preview
		p.RefusalReason = RefusalIncompatibleChip
		got := PreviewRelease(p)
		if got.Ready {
			t.Fatal("refusal reported ready")
		}
		if got.Reason != RefusalIncompatibleChip {
			t.Errorf("reason = %q, want %q", got.Reason, RefusalIncompatibleChip)
		}
	})

	t.Run("incomplete parts treated as no complete release", func(t *testing.T) {
		p := preview
		p.Parts = append([]ReleasePart(nil), p.Parts[:len(p.Parts)-1]...)
		got := PreviewRelease(p)
		if got.Ready {
			t.Fatal("preview with missing part reported ready")
		}
		if got.Reason != RefusalNoCompleteRelease {
			t.Errorf("reason = %q, want %q", got.Reason, RefusalNoCompleteRelease)
		}
	})

	t.Run("missing build number treated as no complete release", func(t *testing.T) {
		p := preview
		p.BuildNumber = 0
		got := PreviewRelease(p)
		if got.Ready {
			t.Fatal("preview without build number reported ready")
		}
		if got.Reason != RefusalNoCompleteRelease {
			t.Errorf("reason = %q, want %q", got.Reason, RefusalNoCompleteRelease)
		}
	})
}

func TestDownloadFlashSetVerifiesEveryPart(t *testing.T) {
	preview, bytesByPart := flowReleasePreview()

	t.Run("downloads and verifies one release", func(t *testing.T) {
		fetcher := &flowPartFetcher{data: bytesByPart}
		set, err := DownloadFlashSet(context.Background(), "esp32", "4MB", preview, fetcher)
		if err != nil {
			t.Fatalf("DownloadFlashSet: %v", err)
		}
		if fetcher.releaseID != preview.ReleaseID {
			t.Errorf("fetched release %d, want %d", fetcher.releaseID, preview.ReleaseID)
		}
		if fetcher.calls != len(requiredFlashPartNames) {
			t.Errorf("fetch calls = %d, want %d", fetcher.calls, len(requiredFlashPartNames))
		}
		if set.Chip != "esp32" || set.FlashSize != "4MB" {
			t.Errorf("chip/flash = %q/%q, want esp32/4MB", set.Chip, set.FlashSize)
		}
		if len(set.Parts) != len(requiredFlashPartNames) {
			t.Fatalf("parts = %d, want %d", len(set.Parts), len(requiredFlashPartNames))
		}
		for i, part := range set.Parts {
			want := preview.Parts[i]
			if part.Name != want.Name || part.SHA256 != want.SHA256 {
				t.Errorf("part %d = %+v, want name=%s sha=%s", i, part, want.Name, want.SHA256)
			}
		}
	})

	t.Run("digest mismatch fails before writing", func(t *testing.T) {
		bad := map[string][]byte{}
		for k, v := range bytesByPart {
			bad[k] = v
		}
		bad["app"] = []byte("tampered-app-payload")
		fetcher := &flowPartFetcher{data: bad}
		if _, err := DownloadFlashSet(context.Background(), "esp32", "4MB", preview, fetcher); err == nil {
			t.Fatal("DownloadFlashSet accepted a part with a mismatched digest")
		}
	})

	t.Run("size mismatch fails", func(t *testing.T) {
		bad := map[string][]byte{}
		for k, v := range bytesByPart {
			bad[k] = v
		}
		bad["bootloader"] = append([]byte(nil), bytesByPart["bootloader"]...)
		bad["bootloader"] = append(bad["bootloader"], 'x')
		fetcher := &flowPartFetcher{data: bad}
		if _, err := DownloadFlashSet(context.Background(), "esp32", "4MB", preview, fetcher); err == nil {
			t.Fatal("DownloadFlashSet accepted a part with a mismatched size")
		}
	})

	t.Run("refused preview fetches nothing", func(t *testing.T) {
		p := preview
		p.RefusalReason = RefusalIncompatibleChip
		fetcher := &flowPartFetcher{data: bytesByPart}
		_, err := DownloadFlashSet(context.Background(), "esp32", "4MB", p, fetcher)
		if err == nil {
			t.Fatal("DownloadFlashSet on a refused preview returned nil error")
		}
		if fetcher.calls != 0 {
			t.Errorf("fetched %d parts for a refused preview, want 0", fetcher.calls)
		}
		var refusal *RefusalError
		if !errors.As(err, &refusal) || refusal.Reason != RefusalIncompatibleChip {
			t.Errorf("error = %v, want RefusalError with incompatible chip", err)
		}
	})
}
