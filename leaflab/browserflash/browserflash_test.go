package browserflash

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"strings"
	"testing"
)

//go:embed testdata/*.bin
var fixtures embed.FS

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := fixtures.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return b
}

func strPtr(s string) *string { return &s }

func changesOf(kv map[string]string) Changes {
	c := Changes{}
	for k, v := range kv {
		c[k] = strPtr(v)
	}
	return c
}

// boardWithIdentity adds the default-NVS identity records the firmware keeps
// in namespace "identity" (credential, pending_cred, ar_mark) to the golden
// board fixture.
func boardWithIdentity(t *testing.T) []byte {
	t.Helper()
	base := fixture(t, "board_nvs.bin")
	st, err := parseNVS(base)
	if err != nil {
		t.Fatalf("parse base board: %v", err)
	}
	ns := map[int]string{}
	for idx, name := range st.namespaces {
		ns[idx] = name
	}
	ns[4] = "identity"
	records := append([]nvsRecord(nil), st.records...)
	for _, kv := range [][2]string{
		{"credential", "dev-credential-1"},
		{"ar_mark", "3"},
	} {
		u, err := strEntries(4, kv[0], kv[1])
		if err != nil {
			t.Fatalf("build identity record %s: %v", kv[0], err)
		}
		records = append(records, nvsRecord{ns: 4, key: kv[0], entries: u})
	}
	img, err := buildNVS(ns, records)
	if err != nil {
		t.Fatalf("build board with identity: %v", err)
	}
	return img
}

func TestNVSBuildMatchesProvisionGolden(t *testing.T) {
	t.Run("basic apply changes", func(t *testing.T) {
		changes := changesOf(map[string]string{
			"api_host":   "dev.example",
			"dev_ota":    "1",
			"enrol_code": "ABC123",
			"mqtt_host":  "rmq.whalenet.dev",
			"mqtt_port":  "40006",
			"mqtt_tls":   "true",
			"wifi_pass":  "a-very-long-wifi-passphrase-over-32-bytes-long",
			"wifi_ssid":  "MySSID",
		})
		got, err := applyChanges(changes)
		if err != nil {
			t.Fatalf("applyChanges: %v", err)
		}
		want := fixture(t, "provision_apply_changes_basic.bin")
		if !bytes.Equal(got, want) {
			t.Fatalf("applyChanges output differs from provision.py golden fixture")
		}
	})

	t.Run("spill across pages", func(t *testing.T) {
		changes := Changes{}
		for i := 0; i < 90; i++ {
			changes[fmt.Sprintf("k%03d", i)] = strPtr(strings.Repeat("v", 40))
		}
		got, err := applyChanges(changes)
		if err != nil {
			t.Fatalf("applyChanges: %v", err)
		}
		want := fixture(t, "provision_apply_changes_spill.bin")
		if !bytes.Equal(got, want) {
			t.Fatalf("multi-page applyChanges output differs from provision.py golden fixture")
		}
	})
}

func TestParseNVSMatchesProvisionParseAndBuild(t *testing.T) {
	board := fixture(t, "board_nvs.bin")
	st, err := parseNVS(board)
	if err != nil {
		t.Fatalf("parseNVS: %v", err)
	}
	ns := map[int]string{}
	for idx, name := range st.namespaces {
		ns[idx] = name
	}
	if ns[1] != "creds" || ns[2] != "config" || ns[3] != "update" {
		t.Fatalf("namespaces = %v, want creds/config/update", ns)
	}
	if v, ok := st.strValue("creds", "wifi_ssid"); !ok || v != "OldNet" {
		t.Fatalf("creds/wifi_ssid = %q, %v; want OldNet", v, ok)
	}
	if v, ok := st.strValue("creds", "wifi_pass"); !ok || v != "secret" {
		t.Fatalf("creds/wifi_pass = %q, %v; want secret", v, ok)
	}
	if v, ok := st.strValue("creds", "api_host"); !ok || v != "old.example" {
		t.Fatalf("creds/api_host = %q, %v; want old.example", v, ok)
	}
	if v, ok := st.strValue("update", "dev_ota"); !ok || v != "1" {
		t.Fatalf("update/dev_ota = %q, %v; want 1", v, ok)
	}
	cfg, ok := st.lookup("config", "device_cfg")
	if !ok {
		t.Fatalf("config/device_cfg missing after parse")
	}
	if !bytes.Contains(cfg.entries, bytes.Repeat([]byte("S"), 70)) {
		t.Fatalf("config/device_cfg blob payload not retained")
	}

	rebuilt, err := buildNVS(ns, st.records)
	if err != nil {
		t.Fatalf("buildNVS: %v", err)
	}
	want := fixture(t, "board_nvs_rebuilt.bin")
	if !bytes.Equal(rebuilt, want) {
		t.Fatalf("parseNVS+buildNVS differs from provision.py parse_nvs+build_nvs golden fixture")
	}
}

func TestParseBoardIdentitySources(t *testing.T) {
	blankNVS := bytes.Repeat([]byte{0xFF}, NVSPartitionSize)
	blankIdentity := bytes.Repeat([]byte{0xFF}, IdentityPartitionSize)
	identityGolden := fixture(t, "identity_golden.bin")

	t.Run("blank board", func(t *testing.T) {
		b, err := ParseBoard(blankNVS, blankIdentity)
		if err != nil {
			t.Fatalf("ParseBoard: %v", err)
		}
		if b.HasIdentity || b.HasCredential || b.HasStoredWifi || b.HasStickerPassword || b.HasAntiRollbackMark {
			t.Fatalf("blank board reported identity: %+v", b)
		}
	})

	t.Run("credential in default nvs", func(t *testing.T) {
		board := boardWithIdentity(t)
		b, err := ParseBoard(board, blankIdentity)
		if err != nil {
			t.Fatalf("ParseBoard: %v", err)
		}
		if !b.HasIdentity || !b.HasCredential || !b.HasAntiRollbackMark {
			t.Fatalf("default nvs identity not detected: %+v", b)
		}
		if b.HasPendingCredential || b.HasStickerPassword {
			t.Fatalf("unexpected pending/sticker flags: %+v", b)
		}
		if b.AntiRollbackMark != 3 {
			t.Fatalf("AntiRollbackMark = %d, want 3", b.AntiRollbackMark)
		}
		if !b.HasStoredWifi {
			t.Fatalf("HasStoredWifi = false, want true for fixture with wifi_ssid")
		}
	})

	t.Run("sticker password and mark in identity partition", func(t *testing.T) {
		b, err := ParseBoard(blankNVS, identityGolden)
		if err != nil {
			t.Fatalf("ParseBoard: %v", err)
		}
		if !b.HasIdentity || !b.HasStickerPassword || !b.HasAntiRollbackMark {
			t.Fatalf("identity partition not detected: %+v", b)
		}
		if b.StickerPassword != "ABCDE12345" {
			t.Fatalf("StickerPassword = %q, want ABCDE12345", b.StickerPassword)
		}
		if b.AntiRollbackMark != 7 {
			t.Fatalf("AntiRollbackMark = %d, want 7", b.AntiRollbackMark)
		}
		if b.HasCredential {
			t.Fatalf("HasCredential = true on board with blank nvs")
		}
	})

	t.Run("pending credential counts as identity", func(t *testing.T) {
		u, err := strEntries(1, "pending_cred", "pending")
		if err != nil {
			t.Fatalf("strEntries: %v", err)
		}
		img, err := buildNVS(map[int]string{1: "identity"}, []nvsRecord{
			{ns: 1, key: "pending_cred", entries: u},
		})
		if err != nil {
			t.Fatalf("buildNVS: %v", err)
		}
		b, err := ParseBoard(img, blankIdentity)
		if err != nil {
			t.Fatalf("ParseBoard: %v", err)
		}
		if !b.HasIdentity || !b.HasPendingCredential || b.HasCredential {
			t.Fatalf("pending credential parse: %+v", b)
		}
	})

	t.Run("higher mark wins across partitions", func(t *testing.T) {
		b, err := ParseBoard(boardWithIdentity(t), identityGolden)
		if err != nil {
			t.Fatalf("ParseBoard: %v", err)
		}
		if !b.HasCredential || !b.HasStickerPassword || !b.HasAntiRollbackMark {
			t.Fatalf("combined board flags: %+v", b)
		}
		if b.AntiRollbackMark != 7 {
			t.Fatalf("AntiRollbackMark = %d, want 7", b.AntiRollbackMark)
		}
	})

	t.Run("wrong partition lengths", func(t *testing.T) {
		if _, err := ParseBoard(make([]byte, 100), blankIdentity); !errors.Is(err, ErrInvalidNVS) {
			t.Fatalf("short nvs err = %v, want ErrInvalidNVS", err)
		}
		if _, err := ParseBoard(blankNVS, make([]byte, 100)); !errors.Is(err, ErrInvalidNVS) {
			t.Fatalf("short identity err = %v, want ErrInvalidNVS", err)
		}
	})
}

func recordFingerprints(st *nvsState) map[nvsRecKey][]byte {
	out := map[nvsRecKey][]byte{}
	for _, rec := range st.records {
		out[nvsRecKey{ns: rec.ns, key: rec.key}] = append([]byte(nil), rec.entries...)
	}
	return out
}

func namespaceOfKey(st *nvsState, key string) (int, bool) {
	for idx, name := range st.namespaces {
		if name == namespaceForKey(key) {
			return idx, true
		}
	}
	return 0, false
}

func TestApplySettingsCriteria(t *testing.T) {
	t.Run("only entered or cleared keys change", func(t *testing.T) {
		board := boardWithIdentity(t)
		before, err := parseNVS(board)
		if err != nil {
			t.Fatalf("parse before: %v", err)
		}
		changes := Changes{
			"wifi_ssid":  strPtr("NewNet"),
			"api_host":   nil,
			"enrol_code": strPtr("NEWCODE"),
			"mqtt_host":  strPtr("mqtt.example"),
			"mqtt_port":  strPtr("1883"),
			"mqtt_tls":   strPtr("false"),
			"dev_ota":    strPtr("0"),
		}
		got, err := ApplySettings(board, changes)
		if err != nil {
			t.Fatalf("ApplySettings: %v", err)
		}
		after, err := parseNVS(got)
		if err != nil {
			t.Fatalf("parse after: %v", err)
		}

		wantValues := map[[2]string]string{
			{"creds", "wifi_ssid"}:  "NewNet",
			{"creds", "wifi_pass"}:  "secret", // untouched
			{"creds", "enrol_code"}: "NEWCODE",
			{"creds", "mqtt_host"}:  "mqtt.example",
			{"creds", "mqtt_port"}:  "1883",
			{"creds", "mqtt_tls"}:   "false",
			{"update", "dev_ota"}:   "0",
		}
		for nskey, want := range wantValues {
			if v, ok := after.strValue(nskey[0], nskey[1]); !ok || v != want {
				t.Errorf("%s/%s = %q, %v; want %q", nskey[0], nskey[1], v, ok, want)
			}
		}
		if _, ok := after.lookup("creds", "api_host"); ok {
			t.Errorf("cleared api_host still present")
		}
		if _, ok := after.lookup("creds", "credential"); ok {
			t.Errorf("credential leaked into creds namespace")
		}

		// Identity records from the default NVS must survive unchanged.
		for _, key := range []string{"credential", "ar_mark"} {
			gotRec, ok := after.lookup("identity", key)
			if !ok {
				t.Fatalf("identity/%s missing after ApplySettings", key)
			}
			wantRec, ok := before.lookup("identity", key)
			if !ok {
				t.Fatalf("identity/%s missing before ApplySettings", key)
			}
			if !bytes.Equal(gotRec.entries, wantRec.entries) {
				t.Errorf("identity/%s record bytes changed", key)
			}
		}

		// Unrelated namespaces are byte-preserved.
		beforeFP := recordFingerprints(before)
		afterFP := recordFingerprints(after)
		cfgBefore, ok := beforeFP[nvsRecKey{ns: 2, key: "device_cfg"}]
		if !ok {
			t.Fatalf("config/device_cfg missing before")
		}
		cfgAfter, ok := afterFP[nvsRecKey{ns: 2, key: "device_cfg"}]
		if !ok || !bytes.Equal(cfgBefore, cfgAfter) {
			t.Fatalf("config/device_cfg record bytes not byte-preserved")
		}

		// The exact set of touched records is the changed keys.
		expectedChanged := map[nvsRecKey]bool{
			{ns: 1, key: "wifi_ssid"}:  true,
			{ns: 1, key: "api_host"}:   true,
			{ns: 1, key: "enrol_code"}: true,
			{ns: 1, key: "mqtt_host"}:  true,
			{ns: 1, key: "mqtt_port"}:  true,
			{ns: 1, key: "mqtt_tls"}:   true,
			{ns: 3, key: "dev_ota"}:    true,
		}
		for k, b := range beforeFP {
			a, exists := afterFP[k]
			if expectedChanged[k] {
				if exists && bytes.Equal(a, b) {
					t.Errorf("expected %v to change", k)
				}
				continue
			}
			if !exists {
				t.Errorf("unrelated record %v was removed", k)
			} else if !bytes.Equal(a, b) {
				t.Errorf("unrelated record %v changed bytes", k)
			}
		}
		for k := range afterFP {
			if _, existed := beforeFP[k]; !existed && !expectedChanged[k] {
				t.Errorf("unexpected new record %v", k)
			}
		}
	})

	t.Run("clear removes only that key", func(t *testing.T) {
		board := fixture(t, "board_nvs.bin")
		before, err := parseNVS(board)
		if err != nil {
			t.Fatalf("parse before: %v", err)
		}
		got, err := ApplySettings(board, Changes{"api_host": nil})
		if err != nil {
			t.Fatalf("ApplySettings clear: %v", err)
		}
		after, err := parseNVS(got)
		if err != nil {
			t.Fatalf("parse after: %v", err)
		}
		if _, ok := after.lookup("creds", "api_host"); ok {
			t.Fatalf("api_host still present after clear")
		}
		beforeFP := recordFingerprints(before)
		afterFP := recordFingerprints(after)
		delete(beforeFP, nvsRecKey{ns: 1, key: "api_host"})
		if len(beforeFP) != len(afterFP) {
			t.Fatalf("record count after clear = %d, want %d", len(afterFP), len(beforeFP))
		}
		for k, b := range beforeFP {
			a, ok := afterFP[k]
			if !ok || !bytes.Equal(a, b) {
				t.Errorf("record %v altered by clearing api_host", k)
			}
		}
	})

	t.Run("setting all documented keys on a blank partition", func(t *testing.T) {
		blank := bytes.Repeat([]byte{0xFF}, NVSPartitionSize)
		changes := changesOf(map[string]string{
			"wifi_ssid":  "MySSID",
			"wifi_pass":  "MyPass",
			"api_host":   "dev.example",
			"mqtt_host":  "rmq.whalenet.dev",
			"mqtt_port":  "40006",
			"mqtt_tls":   "true",
			"enrol_code": "ABC123",
			"dev_ota":    "1",
		})
		got, err := ApplySettings(blank, changes)
		if err != nil {
			t.Fatalf("ApplySettings on blank: %v", err)
		}
		st, err := parseNVS(got)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if v, ok := st.strValue("creds", "wifi_ssid"); !ok || v != "MySSID" {
			t.Errorf("creds/wifi_ssid = %q, %v", v, ok)
		}
		if v, ok := st.strValue("update", "dev_ota"); !ok || v != "1" {
			t.Errorf("update/dev_ota = %q, %v", v, ok)
		}
		if idx, ok := namespaceOfKey(st, "dev_ota"); !ok {
			t.Errorf("dev_ota namespace not update: idx %d", idx)
		}
	})

	t.Run("blank partition creates only creds namespace", func(t *testing.T) {
		blank := bytes.Repeat([]byte{0xFF}, NVSPartitionSize)
		got, err := ApplySettings(blank, Changes{"enrol_code": strPtr("ZZ")})
		if err != nil {
			t.Fatalf("ApplySettings: %v", err)
		}
		st, err := parseNVS(got)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if len(st.namespaces) != 1 || st.namespaces[1] != "creds" {
			t.Fatalf("namespaces = %v, want only creds at idx 1", st.namespaces)
		}
		if v, ok := st.strValue("creds", "enrol_code"); !ok || v != "ZZ" {
			t.Fatalf("creds/enrol_code = %q, %v", v, ok)
		}
	})
}

func TestApplySettingsPowerSafety(t *testing.T) {
	t.Run("every truncation point preserves identity records", func(t *testing.T) {
		board := boardWithIdentity(t)
		blankIdentity := bytes.Repeat([]byte{0xFF}, IdentityPartitionSize)
		changes := Changes{
			"wifi_ssid": strPtr("NewNet"),
			"api_host":  nil,
			"mqtt_host": strPtr("mqtt.example"),
		}
		set := testFlashSet()
		plan, err := Plan(ModeRoutine, set, PlanOptions{NVS: board, Settings: changes})
		if err != nil {
			t.Fatalf("Plan: %v", err)
		}
		if plan.EraseAll {
			t.Fatalf("routine plan must not erase all")
		}

		// Simulate a power loss partway through each NVS page write in order.
		cur := append([]byte(nil), board...)
		check := func(stage string) {
			t.Helper()
			b, err := ParseBoard(cur, blankIdentity)
			if err != nil {
				t.Fatalf("%s: ParseBoard: %v", stage, err)
			}
			if !b.HasIdentity || !b.HasCredential || !b.HasAntiRollbackMark {
				t.Fatalf("%s: identity records lost: %+v", stage, b)
			}
			if b.AntiRollbackMark != 3 {
				t.Fatalf("%s: AntiRollbackMark = %d, want 3", stage, b.AntiRollbackMark)
			}
		}
		check("initial")

		checked := 0
		for _, seg := range plan.Segments {
			if seg.Offset < NVSPartitionOffset || seg.Offset >= NVSPartitionOffset+NVSPartitionSize {
				continue
			}
			base := int(seg.Offset - NVSPartitionOffset)
			beforeSeg := cur
			next := append([]byte(nil), beforeSeg...)
			copy(next[base:base+len(seg.Data)], seg.Data)
			for k := 0; k <= len(seg.Data); k++ {
				img := append([]byte(nil), beforeSeg...)
				copy(img[base:base+k], seg.Data[:k])
				cur = img
				check(fmt.Sprintf("segment %s offset 0x%x prefix %d", seg.Name, seg.Offset, k))
			}
			cur = next
			check(fmt.Sprintf("after segment %s", seg.Name))
			checked++
		}
		if checked == 0 {
			t.Fatalf("routine plan had no NVS segments to truncate")
		}
	})

	t.Run("new entries go to erased pages with higher sequence numbers", func(t *testing.T) {
		board := boardWithIdentity(t)
		before, err := parseNVS(board)
		if err != nil {
			t.Fatalf("parse before: %v", err)
		}
		maxSeq := uint32(0)
		for _, seq := range before.pageSeqs {
			if seq > maxSeq {
				maxSeq = seq
			}
		}
		got, err := ApplySettings(board, Changes{"wifi_ssid": strPtr("NewNet")})
		if err != nil {
			t.Fatalf("ApplySettings: %v", err)
		}
		after, err := parseNVS(got)
		if err != nil {
			t.Fatalf("parse after: %v", err)
		}
		if len(after.pageSeqs) <= len(before.pageSeqs) {
			t.Fatalf("no new NVS page written: seqs before %v after %v", before.pageSeqs, after.pageSeqs)
		}
		for _, seq := range after.pageSeqs[len(before.pageSeqs):] {
			if seq <= maxSeq {
				t.Fatalf("new page seq %d not greater than existing max %d", seq, maxSeq)
			}
		}
		// Original pages keep their bytes except possibly cleared bitmap bits.
		for _, slot := range before.pageSlots {
			oldPg := board[slot*NVSPageSize : (slot+1)*NVSPageSize]
			newPg := got[slot*NVSPageSize : (slot+1)*NVSPageSize]
			if !bytes.Equal(oldPg[:32], newPg[:32]) {
				t.Fatalf("page %d header rewritten", slot)
			}
			for i := 32; i < NVSPageSize; i++ {
				if oldPg[i]&newPg[i] != newPg[i] {
					t.Fatalf("page %d byte %d gained a bit (not a clear-only write)", slot, i)
				}
			}
		}
	})

	t.Run("insufficient free pages returns ErrNoSpace and writes nothing", func(t *testing.T) {
		// Fill all usable pages, leaving only the one kept-free page.
		ns := map[int]string{1: "creds"}
		var records []nvsRecord
		for i := 0; i < 190; i++ {
			key := fmt.Sprintf("k%03d", i)
			u, err := strEntries(1, key, "v")
			if err != nil {
				t.Fatalf("strEntries: %v", err)
			}
			records = append(records, nvsRecord{ns: 1, key: key, entries: u})
		}
		board, err := buildNVS(ns, records)
		if err != nil {
			t.Fatalf("buildNVS: %v", err)
		}
		free := freePageSlots(board)
		if len(free) != 1 {
			t.Fatalf("fixture free pages = %d, want 1", len(free))
		}
		out, err := ApplySettings(board, Changes{"new_key": strPtr("x")})
		if !errors.Is(err, ErrNoSpace) {
			t.Fatalf("err = %v, want ErrNoSpace", err)
		}
		if out != nil {
			t.Fatalf("ApplySettings returned bytes on error")
		}
	})

	t.Run("leaves at least one free page", func(t *testing.T) {
		board := boardWithIdentity(t)
		got, err := ApplySettings(board, Changes{
			"wifi_ssid": strPtr("NewNet"),
			"enrol_code": strPtr("CODE"),
		})
		if err != nil {
			t.Fatalf("ApplySettings: %v", err)
		}
		if free := freePageSlots(got); len(free) < 1 {
			t.Fatalf("no erased page left after ApplySettings")
		}
	})

	t.Run("clear-only on a full partition needs no new page", func(t *testing.T) {
		ns := map[int]string{1: "creds"}
		var records []nvsRecord
		for i := 0; i < 190; i++ {
			key := fmt.Sprintf("k%03d", i)
			u, err := strEntries(1, key, "v")
			if err != nil {
				t.Fatalf("strEntries: %v", err)
			}
			records = append(records, nvsRecord{ns: 1, key: key, entries: u})
		}
		board, err := buildNVS(ns, records)
		if err != nil {
			t.Fatalf("buildNVS: %v", err)
		}
		got, err := ApplySettings(board, Changes{"k000": nil})
		if err != nil {
			t.Fatalf("ApplySettings clear on full partition: %v", err)
		}
		st, err := parseNVS(got)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if _, ok := st.lookup("creds", "k000"); ok {
			t.Fatalf("k000 still present after clear")
		}
	})
}

func testFlashSet() FlashSet {
	return FlashSet{
		Chip:      "esp32",
		FlashSize: "4MB",
		Parts: []FlashPart{
			{Name: "bootloader", Offset: 0x1000, Size: 0x100, SHA256: "00", Data: bytes.Repeat([]byte{0xAA}, 0x100)},
			{Name: "partitions", Offset: 0x8000, Size: 0x80, SHA256: "00", Data: bytes.Repeat([]byte{0xBB}, 0x80)},
			{Name: "otadata", Offset: 0xe000, Size: 0x40, SHA256: "00", Data: bytes.Repeat([]byte{0xCC}, 0x40)},
			{Name: "app", Offset: 0x10000, Size: 0x200, SHA256: "00", Data: bytes.Repeat([]byte{0xDD}, 0x200)},
		},
	}
}

func TestPlanModes(t *testing.T) {
	identity := fixture(t, "identity_golden.bin")

	t.Run("routine order and no identity write", func(t *testing.T) {
		board := boardWithIdentity(t)
		plan, err := Plan(ModeRoutine, testFlashSet(), PlanOptions{
			NVS:      board,
			Settings: Changes{"wifi_ssid": strPtr("NewNet")},
		})
		if err != nil {
			t.Fatalf("Plan routine: %v", err)
		}
		if plan.EraseAll {
			t.Fatalf("routine EraseAll = true")
		}
		if len(plan.Segments) < 5 {
			t.Fatalf("routine segments = %d, want base + nvs page", len(plan.Segments))
		}
		wantNames := []string{"bootloader", "partitions", "app", "otadata"}
		for i, name := range wantNames {
			if plan.Segments[i].Name != name {
				t.Fatalf("segment %d = %q, want %q", i, plan.Segments[i].Name, name)
			}
		}
		for _, seg := range plan.Segments {
			if seg.Offset >= IdentityPartitionOffset && seg.Offset < IdentityPartitionOffset+IdentityPartitionSize {
				t.Fatalf("routine segment %s addresses identity partition at 0x%x", seg.Name, seg.Offset)
			}
			if seg.Name == "identity" {
				t.Fatalf("routine plan writes identity partition")
			}
		}
		prevOff := uint32(0)
		for _, seg := range plan.Segments[4:] {
			if seg.Name != "nvs" {
				t.Fatalf("trailing segment = %q, want nvs", seg.Name)
			}
			if seg.Offset < NVSPartitionOffset || seg.Offset+uint32(len(seg.Data)) > NVSPartitionOffset+NVSPartitionSize {
				t.Fatalf("nvs segment offset 0x%x outside nvs partition", seg.Offset)
			}
			if seg.Offset <= prevOff {
				t.Fatalf("nvs segments out of order: 0x%x after 0x%x", seg.Offset, prevOff)
			}
			prevOff = seg.Offset
		}
	})

	t.Run("offsets come from the flash set", func(t *testing.T) {
		set := testFlashSet()
		set.Parts[0].Offset = 0x2000
		set.Parts[1].Offset = 0x9000 - 0x1000 // non-default partitions offset
		set.Parts[2].Offset = 0xd000
		set.Parts[3].Offset = 0x20000
		plan, err := Plan(ModeRoutine, set, PlanOptions{})
		if err != nil {
			t.Fatalf("Plan: %v", err)
		}
		want := []uint32{0x2000, 0x8000, 0x20000, 0xd000}
		for i, off := range want {
			if plan.Segments[i].Offset != off {
				t.Fatalf("segment %d offset = 0x%x, want 0x%x", i, plan.Segments[i].Offset, off)
			}
		}
	})

	t.Run("new board writes identity first and keeps settings", func(t *testing.T) {
		board := fixture(t, "board_nvs.bin")
		plan, err := Plan(ModeNewBoard, testFlashSet(), PlanOptions{
			NVS:      board,
			Settings: Changes{"wifi_ssid": strPtr("NewNet")},
			Identity: identity,
		})
		if err != nil {
			t.Fatalf("Plan new board: %v", err)
		}
		if plan.EraseAll {
			t.Fatalf("new board plan must not erase all")
		}
		if plan.Segments[0].Name != "identity" || plan.Segments[0].Offset != IdentityPartitionOffset {
			t.Fatalf("first segment = %s @0x%x, want identity @0x3D0000", plan.Segments[0].Name, plan.Segments[0].Offset)
		}
		if !bytes.Equal(plan.Segments[0].Data, identity) {
			t.Fatalf("identity segment data mismatch")
		}
		// Applying the plan to the board must keep stored config/update records.
		img := append([]byte(nil), board...)
		for _, seg := range plan.Segments {
			if seg.Offset >= NVSPartitionOffset && seg.Offset < NVSPartitionOffset+NVSPartitionSize {
				copy(img[int(seg.Offset-NVSPartitionOffset):], seg.Data)
			}
		}
		st, err := parseNVS(img)
		if err != nil {
			t.Fatalf("parse applied new board plan: %v", err)
		}
		if _, ok := st.lookup("config", "device_cfg"); !ok {
			t.Fatalf("new board plan erased stored config")
		}
		if v, ok := st.strValue("update", "dev_ota"); !ok || v != "1" {
			t.Fatalf("new board plan changed dev_ota: %q, %v", v, ok)
		}
		if v, ok := st.strValue("creds", "wifi_ssid"); !ok || v != "NewNet" {
			t.Fatalf("new board wifi_ssid = %q, %v", v, ok)
		}
	})

	t.Run("leftover data that is not LeafLab's is replaced with fresh settings", func(t *testing.T) {
		foreign, err := strEntries(1, "ssid", "factory")
		if err != nil {
			t.Fatalf("strEntries: %v", err)
		}
		otherFirmware, err := buildNVS(map[int]string{1: "nvs.net80211"}, []nvsRecord{{ns: 1, key: "ssid", entries: foreign}})
		if err != nil {
			t.Fatalf("buildNVS: %v", err)
		}
		boards := map[string][]byte{
			"not NVS":        bytes.Repeat([]byte{0xA5}, NVSPartitionSize),
			"other firmware": otherFirmware,
		}
		settings := Changes{"wifi_ssid": strPtr("NewNet")}
		want, err := applyChanges(settings)
		if err != nil {
			t.Fatalf("applyChanges: %v", err)
		}
		for name, board := range boards {
			// Routine covers a retry after only the identity was written.
			for _, mode := range []Mode{ModeNewBoard, ModeRoutine} {
				plan, err := Plan(mode, testFlashSet(), PlanOptions{NVS: board, Settings: settings, Identity: identity})
				if err != nil {
					t.Fatalf("%s %s: %v", name, mode, err)
				}
				var got []byte
				for _, seg := range plan.Segments {
					if seg.Name == "nvs" {
						got = seg.Data
					}
				}
				if !bytes.Equal(got, want) {
					t.Fatalf("%s %s: nvs segment is not a fresh settings image", name, mode)
				}
			}
		}
	})

	t.Run("new board requires identity image", func(t *testing.T) {
		if _, err := Plan(ModeNewBoard, testFlashSet(), PlanOptions{}); err == nil {
			t.Fatalf("expected error without identity image")
		}
		if _, err := Plan(ModeNewBoard, testFlashSet(), PlanOptions{Identity: make([]byte, 100)}); err == nil {
			t.Fatalf("expected error for short identity image")
		}
	})

	t.Run("reenrol erases everything and writes fresh settings plus identity", func(t *testing.T) {
		board := fixture(t, "board_nvs.bin")
		plan, err := Plan(ModeReenrol, testFlashSet(), PlanOptions{
			NVS:      board,
			Settings: Changes{"wifi_ssid": strPtr("FreshNet"), "enrol_code": strPtr("NEWCODE")},
			Identity: identity,
		})
		if err != nil {
			t.Fatalf("Plan reenrol: %v", err)
		}
		if !plan.EraseAll {
			t.Fatalf("reenrol EraseAll = false")
		}
		var nvsSeg, idSeg *Segment
		for i := range plan.Segments {
			seg := &plan.Segments[i]
			switch seg.Name {
			case "nvs":
				nvsSeg = seg
			case "identity":
				idSeg = seg
			}
		}
		if nvsSeg == nil || nvsSeg.Offset != NVSPartitionOffset {
			t.Fatalf("reenrol nvs segment missing or misplaced")
		}
		if idSeg == nil || idSeg.Offset != IdentityPartitionOffset || !bytes.Equal(idSeg.Data, identity) {
			t.Fatalf("reenrol identity segment missing or misplaced")
		}
		st, err := parseNVS(nvsSeg.Data)
		if err != nil {
			t.Fatalf("parse fresh nvs: %v", err)
		}
		if _, ok := st.lookup("config", "device_cfg"); ok {
			t.Fatalf("reenrol kept stored config")
		}
		if v, ok := st.strValue("creds", "wifi_ssid"); !ok || v != "FreshNet" {
			t.Fatalf("reenrol wifi_ssid = %q, %v", v, ok)
		}
		if v, ok := st.strValue("creds", "enrol_code"); !ok || v != "NEWCODE" {
			t.Fatalf("reenrol enrol_code = %q, %v", v, ok)
		}
		if _, ok := st.lookup("creds", "api_host"); ok {
			t.Fatalf("reenrol kept old api_host")
		}
	})

	t.Run("rejects invalid flash sets and modes", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*FlashSet)
		}{
			{"missing part", func(s *FlashSet) { s.Parts = s.Parts[:3] }},
			{"identity part", func(s *FlashSet) {
				s.Parts = append(s.Parts, FlashPart{Name: "identity", Offset: IdentityPartitionOffset, Size: 4, Data: []byte{1, 2, 3, 4}})
			}},
			{"overlapping identity", func(s *FlashSet) {
				s.Parts[3].Offset = IdentityPartitionOffset
			}},
			{"duplicate part", func(s *FlashSet) {
				s.Parts = append(s.Parts, s.Parts[0])
			}},
			{"size mismatch", func(s *FlashSet) {
				s.Parts[0].Size = 5
			}},
			{"empty data", func(s *FlashSet) {
				s.Parts[0].Data = nil
				s.Parts[0].Size = 0
			}},
		}
		for _, tc := range cases {
			set := testFlashSet()
			tc.mutate(&set)
			if _, err := Plan(ModeRoutine, set, PlanOptions{}); err == nil {
				t.Errorf("%s: expected error", tc.name)
			}
		}
		if _, err := Plan(Mode("bogus"), testFlashSet(), PlanOptions{}); err == nil {
			t.Errorf("bogus mode: expected error")
		}
		if _, err := Plan(ModeRoutine, testFlashSet(), PlanOptions{Settings: Changes{"wifi_ssid": strPtr("x")}}); err == nil {
			t.Errorf("routine with settings but no NVS: expected error")
		}
		if _, err := Plan(ModeReenrol, testFlashSet(), PlanOptions{Settings: Changes{"wifi_ssid": strPtr("x")}}); err == nil {
			t.Errorf("reenrol without identity: expected error")
		}
	})
}

func TestIdentityImage(t *testing.T) {
	t.Run("matches identity_image.py golden", func(t *testing.T) {
		got, err := makeIdentityImage("ABCDE12345", 7)
		if err != nil {
			t.Fatalf("makeIdentityImage: %v", err)
		}
		want := fixture(t, "identity_golden.bin")
		if !bytes.Equal(got, want) {
			t.Fatalf("identity image differs from identity_image.py golden fixture")
		}
	})

	t.Run("new identity image shape and random sticker password", func(t *testing.T) {
		seen := map[string]bool{}
		for i := 0; i < 32; i++ {
			img, err := NewIdentityImage()
			if err != nil {
				t.Fatalf("NewIdentityImage: %v", err)
			}
			if len(img.Image) != IdentityPartitionSize {
				t.Fatalf("image length = %d, want %d", len(img.Image), IdentityPartitionSize)
			}
			if len(img.StickerPassword) != 10 {
				t.Fatalf("sticker password %q length = %d, want 10", img.StickerPassword, len(img.StickerPassword))
			}
			for _, c := range img.StickerPassword {
				if !((c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
					t.Fatalf("sticker password %q has out-of-alphabet character %q", img.StickerPassword, c)
				}
			}
			if img.AntiRollbackMark != 0 {
				t.Fatalf("AntiRollbackMark = %d, want 0", img.AntiRollbackMark)
			}
			seen[img.StickerPassword] = true

			b, err := ParseBoard(bytes.Repeat([]byte{0xFF}, NVSPartitionSize), img.Image)
			if err != nil {
				t.Fatalf("ParseBoard new image: %v", err)
			}
			if !b.HasIdentity || !b.HasStickerPassword || !b.HasAntiRollbackMark {
				t.Fatalf("new identity flags: %+v", b)
			}
			if b.StickerPassword != img.StickerPassword {
				t.Fatalf("parsed sticker password = %q, want %q", b.StickerPassword, img.StickerPassword)
			}
			if b.AntiRollbackMark != 0 {
				t.Fatalf("parsed AntiRollbackMark = %d, want 0", b.AntiRollbackMark)
			}
			if !bytes.Contains(img.Image, []byte(img.StickerPassword)) {
				t.Fatalf("image does not contain its sticker password")
			}
			if bytes.Contains(img.Image, []byte("credential")) || bytes.Contains(img.Image, []byte("device_key")) {
				t.Fatalf("identity image must not contain device credential data")
			}
			// Pages after the first stay erased.
			for off := NVSPageSize; off < len(img.Image); off += NVSPageSize {
				pg := img.Image[off : off+NVSPageSize]
				if !bytes.Equal(pg, bytes.Repeat([]byte{0xFF}, NVSPageSize)) {
					t.Fatalf("non-erased trailing identity page at 0x%x", off)
				}
			}
		}
		if len(seen) < 32 {
			t.Fatalf("sticker passwords repeated: %d unique out of 32", len(seen))
		}
	})
}

func TestDeviceID(t *testing.T) {
	got, err := DeviceID([]byte{0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0xFF})
	if err != nil {
		t.Fatalf("DeviceID: %v", err)
	}
	if got != "leaflab-aabbccddeeff" {
		t.Fatalf("DeviceID = %q", got)
	}
	if _, err := DeviceID([]byte{1, 2, 3}); err == nil {
		t.Fatalf("expected error for short MAC")
	}
}
