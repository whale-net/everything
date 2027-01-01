package browserflash

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// SupportedBrowserGuidance names the desktop browsers that can reach a USB
// serial port and is shown before any input is asked for.
const SupportedBrowserGuidance = "Flashing over USB needs the Web Serial API. Use current Chrome or Edge on a desktop computer (Windows, macOS or Linux). Firefox and Safari cannot reach a USB serial port."

// Support says whether this browser can reach a serial port and, when it
// cannot, which browsers work.
type Support struct {
	Supported bool
	Message   string
}

// BrowserSupport reports whether a browser exposing navigator.serial can
// flash, with the guidance to show when it cannot.
func BrowserSupport(hasSerial bool) Support {
	if hasSerial {
		return Support{Supported: true, Message: "This browser can reach a USB serial port."}
	}
	return Support{Supported: false, Message: SupportedBrowserGuidance}
}

// Remedy is one thing to check when no board's serial port can be selected
// or opened.
type Remedy struct {
	Title string
	Text  string
	Links []RemedyLink
}

// RemedyLink is a download offered with a remedy.
type RemedyLink struct {
	Label string
	URL   string
}

// PortRemedies explains how to fix a board that cannot be selected or
// opened: a missing driver, port permission, or a port held by another
// program.
func PortRemedies() []Remedy {
	return []Remedy{
		{
			Title: "USB serial driver",
			Text: "If the board does not appear as a port, install the USB serial driver for its chip: CP210x (Silicon Labs) or CH340/CH343 (WCH). " +
				"On Windows, a missing driver shows in Device Manager as a device with a warning mark (error code 28), and its name usually says which chip it is; " +
				"if not, installing both drivers is safe. Windows Update's optional updates may also offer the driver. " +
				"After installing, unplug the board, plug it back in and try again.",
			Links: []RemedyLink{
				{Label: "CP210x driver (Silicon Labs)", URL: "https://www.silabs.com/developer-tools/usb-to-uart-bridge-vcp-drivers"},
				{Label: "CH340 driver (WCH)", URL: "https://www.wch-ic.com/downloads/CH341SER_EXE.html"},
				{Label: "CH343 driver (WCH)", URL: "https://www.wch-ic.com/downloads/CH343SER_EXE.html"},
			},
		},
		{
			Title: "Port permission",
			Text:  "On Linux, give your user access to serial ports: add yourself to the dialout (or uucp) group or install a udev rule, then sign out and back in.",
		},
		{
			Title: "Port in use",
			Text:  "Close serial monitors, IDEs and any other browser tab using the board's port, then unplug the board and plug it back in.",
		},
	}
}

// ReleaseRefusal reports why no release can be installed on a board.
type ReleaseRefusal string

const (
	RefusalNone              ReleaseRefusal = ""
	RefusalNoCompleteRelease ReleaseRefusal = "no_complete_release"
	RefusalIncompatibleChip  ReleaseRefusal = "incompatible_chip"
)

// ReleasePart is one part of a release's USB flash set as the page previews
// it before downloading the bytes.
type ReleasePart struct {
	Name   string `json:"name"`
	Offset int64  `json:"offset"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// ReleasePreview is the payload of GET /flash/release.
type ReleasePreview struct {
	BuildNumber   int64          `json:"build_number"`
	ReleaseID     int64          `json:"release_id"`
	Parts         []ReleasePart  `json:"parts"`
	RefusalReason ReleaseRefusal `json:"refusal_reason"`
}

// PreviewResult is what the page can tell the user about the newest release
// for a connected board: the build number or why nothing can be installed.
type PreviewResult struct {
	Ready       bool
	BuildNumber int64
	ReleaseID   int64
	Reason      ReleaseRefusal
	Message     string
	Parts       []ReleasePart
}

// RefusalError marks a release that cannot be installed because no complete
// or compatible release exists.
type RefusalError struct {
	Reason  ReleaseRefusal
	Message string
}

func (e *RefusalError) Error() string { return e.Message }

// NormalizeChipType canonicalizes the chip name read from the board.
func NormalizeChipType(chip string) string {
	return strings.ToLower(strings.TrimSpace(chip))
}

// NormalizeFlashSize canonicalizes the flash size label read from the board.
func NormalizeFlashSize(size string) string {
	return strings.ToUpper(strings.TrimSpace(size))
}

// PreviewRelease decides what the page shows for a release preview: the
// latest build number, or the reason nothing can be installed.
func PreviewRelease(p ReleasePreview) PreviewResult {
	switch p.RefusalReason {
	case RefusalNoCompleteRelease:
		return PreviewResult{
			Reason:  RefusalNoCompleteRelease,
			Message: "No complete release is available to install right now, so nothing can be flashed.",
		}
	case RefusalIncompatibleChip:
		return PreviewResult{
			Reason:  RefusalIncompatibleChip,
			Message: "No complete release matches this board's chip type and flash size, so nothing can be flashed.",
		}
	case RefusalNone:
	default:
		return PreviewResult{
			Reason:  RefusalNoCompleteRelease,
			Message: "No complete release is available to install right now, so nothing can be flashed.",
		}
	}
	if p.BuildNumber <= 0 || p.ReleaseID <= 0 || !completeReleaseParts(p.Parts) {
		return PreviewResult{
			Reason:  RefusalNoCompleteRelease,
			Message: "No complete release is available to install right now, so nothing can be flashed.",
		}
	}
	return PreviewResult{
		Ready:       true,
		BuildNumber: p.BuildNumber,
		ReleaseID:   p.ReleaseID,
		Parts:       append([]ReleasePart(nil), p.Parts...),
		Message:     fmt.Sprintf("Build %d is the latest release for this board.", p.BuildNumber),
	}
}

func completeReleaseParts(parts []ReleasePart) bool {
	if len(parts) != len(requiredFlashPartNames) {
		return false
	}
	seen := make(map[string]bool, len(parts))
	for _, p := range parts {
		if p.Name == "" || strings.TrimSpace(p.SHA256) == "" || p.Offset < 0 || p.Size < 0 {
			return false
		}
		if seen[p.Name] {
			return false
		}
		seen[p.Name] = true
	}
	for _, name := range requiredFlashPartNames {
		if !seen[name] {
			return false
		}
	}
	return true
}

// PartFetcher downloads one part of a release's USB flash set.
type PartFetcher interface {
	FetchPart(ctx context.Context, releaseID int64, partName string) ([]byte, error)
}

// ErrPartCheck marks a downloaded part whose size or digest does not match its release.
var ErrPartCheck = errors.New("firmware part failed its check")

// VerifyPart checks one downloaded part against the release's recorded size
// and SHA-256 digest.
func VerifyPart(part ReleasePart, data []byte) error {
	if len(data) == 0 {
		return fmt.Errorf("%w: part %q has no data", ErrPartCheck, part.Name)
	}
	if part.Size > 0 && int64(len(data)) != part.Size {
		return fmt.Errorf("%w: part %q is %d bytes, want %d", ErrPartCheck, part.Name, len(data), part.Size)
	}
	want := strings.ToLower(strings.TrimSpace(part.SHA256))
	if want == "" {
		return fmt.Errorf("%w: part %q has no digest", ErrPartCheck, part.Name)
	}
	sum := sha256.Sum256(data)
	got := hex.EncodeToString(sum[:])
	if got != want {
		return fmt.Errorf("%w: part %q digest does not match the release", ErrPartCheck, part.Name)
	}
	return nil
}

// DownloadFlashSet downloads every part of one release and verifies each
// part's size and digest before returning the complete flash set. It only
// reads from LeafLab; nothing is written to the board.
func DownloadFlashSet(ctx context.Context, chip, flashSize string, preview ReleasePreview, fetcher PartFetcher) (FlashSet, error) {
	result := PreviewRelease(preview)
	if !result.Ready {
		return FlashSet{}, &RefusalError{Reason: result.Reason, Message: result.Message}
	}
	if fetcher == nil {
		return FlashSet{}, fmt.Errorf("browserflash: no part fetcher")
	}
	flashSet := FlashSet{
		Chip:      chip,
		FlashSize: flashSize,
		Parts:     make([]FlashPart, 0, len(preview.Parts)),
	}
	for _, part := range preview.Parts {
		data, err := fetcher.FetchPart(ctx, preview.ReleaseID, part.Name)
		if err != nil {
			return FlashSet{}, fmt.Errorf("browserflash: fetch part %q of release %d: %w", part.Name, preview.ReleaseID, err)
		}
		if err := VerifyPart(part, data); err != nil {
			return FlashSet{}, err
		}
		flashSet.Parts = append(flashSet.Parts, FlashPart{
			Name:   part.Name,
			Offset: uint32(part.Offset),
			Size:   uint32(part.Size),
			SHA256: strings.ToLower(strings.TrimSpace(part.SHA256)),
			Data:   data,
		})
	}
	if _, err := flashParts(flashSet); err != nil {
		return FlashSet{}, err
	}
	return flashSet, nil
}
