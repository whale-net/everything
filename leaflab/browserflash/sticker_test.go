package browserflash

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

const stickerTestPassword = "ABCD123456"

func stickerTestBoard() Board {
	return Board{HasIdentity: true, HasStickerPassword: true, StickerPassword: stickerTestPassword}
}

func TestDecideStickerOwnershipCases(t *testing.T) {
	cases := []struct {
		name       string
		ownership  BoardOwnership
		wantShow   bool
		wantReason StickerReason
	}{
		{"new board", OwnershipNone, true, StickerReasonShown},
		{"unowned", OwnershipUnowned, true, StickerReasonShown},
		{"caller owns", OwnershipCaller, true, StickerReasonShown},
		{"other owner", OwnershipOther, false, StickerReasonOwnedByOther},
		{"unspecified", OwnershipUnspecified, false, StickerReasonUnspecified},
		{"empty ownership", "", false, StickerReasonUnspecified},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			view := DecideSticker(StickerInput{Board: stickerTestBoard(), Check: BoardCheck{Ownership: tc.ownership}})
			if view.Show != tc.wantShow {
				t.Fatalf("Show = %v, want %v", view.Show, tc.wantShow)
			}
			if view.Reason != tc.wantReason {
				t.Fatalf("Reason = %q, want %q", view.Reason, tc.wantReason)
			}
			if tc.wantShow && view.Password != stickerTestPassword {
				t.Fatalf("Password = %q, want the board's password", view.Password)
			}
			if !tc.wantShow {
				if view.Password != "" {
					t.Fatal("withheld view carries a password")
				}
				if view.Message == "" || view.WhatToTry == "" {
					t.Fatal("withheld view must say why and what to try")
				}
				if view.Message == OwnedByOtherMessage {
					t.Fatal("withheld view reuses the nothing-was-written message")
				}
			}
		})
	}
}

func TestDecideStickerCheckFailureWithholds(t *testing.T) {
	view := DecideSticker(StickerInput{
		Board:    stickerTestBoard(),
		Check:    BoardCheck{Ownership: OwnershipNone},
		CheckErr: errors.New("lookup failed"),
	})
	if view.Show || view.Password != "" {
		t.Fatal("a failed /flash/board check must withhold the password")
	}
	if view.Reason != StickerReasonCheckFailed {
		t.Fatalf("Reason = %q, want %q", view.Reason, StickerReasonCheckFailed)
	}
}

func TestDecideStickerReadFailureWithholds(t *testing.T) {
	view := DecideSticker(StickerInput{BoardReadErr: errors.New("serial read failed"), Check: BoardCheck{Ownership: OwnershipNone}})
	if view.Show || view.Reason != StickerReasonBoardReadFailed {
		t.Fatalf("view = %+v, want withheld board_read_failed", view)
	}
}

func TestDecideStickerNoIdentityWithholds(t *testing.T) {
	view := DecideSticker(StickerInput{Board: Board{}, Check: BoardCheck{Ownership: OwnershipNone}})
	if view.Show || view.Reason != StickerReasonNoIdentity {
		t.Fatalf("view = %+v, want withheld no_identity", view)
	}
}

func TestStickerPasswordRoundTripsThroughIdentityPartition(t *testing.T) {
	img, err := NewIdentityImage()
	if err != nil {
		t.Fatal(err)
	}
	flasher := guardTestFlasherFor(t, nil, img.Image)
	board, err := ReadStickerBoard(context.Background(), flasher)
	if err != nil {
		t.Fatalf("ReadStickerBoard: %v", err)
	}
	if board.StickerPassword != img.StickerPassword {
		t.Fatalf("read back %q, want %q", board.StickerPassword, img.StickerPassword)
	}
	view := DecideSticker(StickerInput{Board: board, Check: BoardCheck{Ownership: OwnershipNone}})
	if !view.Show || view.Password != img.StickerPassword {
		t.Fatalf("new-board view = %+v, want the generated password shown", view)
	}
}

func TestStickerUnparseableIdentityWithholds(t *testing.T) {
	garbage := bytes.Repeat([]byte{0x5A}, IdentityPartitionSize)
	flasher := guardTestFlasherFor(t, nil, garbage)
	board, err := ReadStickerBoard(context.Background(), flasher)
	view := DecideSticker(StickerInput{Board: board, BoardReadErr: err, Check: BoardCheck{Ownership: OwnershipNone}})
	if view.Show || view.Password != "" {
		t.Fatalf("unparseable identity must not show a password: %+v", view)
	}
}

func TestStickerErasedIdentityWithholds(t *testing.T) {
	erased := bytes.Repeat([]byte{0xFF}, IdentityPartitionSize)
	flasher := guardTestFlasherFor(t, nil, erased)
	board, err := ReadStickerBoard(context.Background(), flasher)
	view := DecideSticker(StickerInput{Board: board, BoardReadErr: err, Check: BoardCheck{Ownership: OwnershipNone}})
	if view.Show || view.Password != "" {
		t.Fatalf("erased identity must not show a password: %+v", view)
	}
}

func TestStickerDoesNotNeedAReleaseOrChip(t *testing.T) {
	img, err := NewIdentityImage()
	if err != nil {
		t.Fatal(err)
	}
	flasher := guardTestFlasherFor(t, nil, img.Image)
	flasher.ChipValue = "esp8266"
	board, err := ReadStickerBoard(context.Background(), flasher)
	if err != nil {
		t.Fatalf("ReadStickerBoard with an incompatible chip: %v", err)
	}
	view := DecideSticker(StickerInput{Board: board, Check: BoardCheck{Ownership: OwnershipUnowned}})
	if !view.Show {
		t.Fatal("an incompatible chip or missing release must not hide the stored password")
	}
}

func TestStickerWithheldTextNeverCarriesPassword(t *testing.T) {
	views := []StickerView{
		DecideSticker(StickerInput{Board: stickerTestBoard(), Check: BoardCheck{Ownership: OwnershipOther}}),
		DecideSticker(StickerInput{Board: stickerTestBoard(), Check: BoardCheck{Ownership: OwnershipUnspecified}}),
		DecideSticker(StickerInput{Board: stickerTestBoard(), CheckErr: errors.New("x")}),
	}
	for _, v := range views {
		if strings.Contains(v.Message+v.WhatToTry, stickerTestPassword) {
			t.Fatalf("withheld text leaks the password: %+v", v)
		}
	}
}

const stickerFileTestDeviceID = "leaflab-a4cf12f0e9b1"

func TestBuildStickerFileNamesFileAfterDeviceID(t *testing.T) {
	file, err := BuildStickerFile(stickerFileTestDeviceID, stickerTestPassword)
	if err != nil {
		t.Fatal(err)
	}
	if want := stickerFileTestDeviceID + "-sticker-password.txt"; file.Name != want {
		t.Fatalf("Name = %q, want %q", file.Name, want)
	}
}

func TestBuildStickerFileHoldsBoardPasswordAndPurpose(t *testing.T) {
	file, err := BuildStickerFile(stickerFileTestDeviceID, stickerTestPassword)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Board: " + stickerFileTestDeviceID,
		"Hotspot name: " + stickerFileTestDeviceID,
		"Sticker password: " + stickerTestPassword,
		"What it is for:",
	} {
		if !strings.Contains(file.Content, want) {
			t.Fatalf("content missing %q:\n%s", want, file.Content)
		}
	}
}

func TestBuildStickerFileRefusesMissingDeviceIDOrPassword(t *testing.T) {
	if _, err := BuildStickerFile("", stickerTestPassword); err == nil {
		t.Fatal("empty device ID must be refused")
	}
	if _, err := BuildStickerFile(stickerFileTestDeviceID, ""); err == nil {
		t.Fatal("empty password must be refused")
	}
}

func TestStickerFileNameKeepsOnlyDownloadSafeCharacters(t *testing.T) {
	got := stickerFileNameFor("leaflab/../a b?.txt")
	if want := "leaflab----a-b--txt-sticker-password.txt"; got != want {
		t.Fatalf("stickerFileNameFor = %q, want %q", got, want)
	}
}
