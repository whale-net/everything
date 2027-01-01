package boards

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	configpb "github.com/whale-net/everything/firmware/proto/config"
)

// boardKnowledgeReturnedContent gathers every string the package can return to
// the agent: description facts, guidance, troubleshooting, wiring and error text.
func boardKnowledgeReturnedContent(desc Description) []string {
	var out []string
	add := func(s string) {
		if s != "" {
			out = append(out, s)
		}
	}
	add(desc.Name)
	out = append(out, desc.IdentifyingFeatures...)
	for _, pin := range desc.Pins {
		add(pin.Name)
		add(pin.GPIO)
		add(pin.Function)
	}
	for _, entries := range [][]Entry{desc.ButtonLED, desc.Modes, desc.Flashing, desc.Provisioning, desc.FirstReading} {
		for _, entry := range entries {
			add(entry.Title)
			add(entry.Summary)
			for _, step := range entry.Steps {
				add(step.Do)
				add(step.Check)
			}
		}
	}
	for _, ts := range desc.Troubleshooting {
		add(ts.Symptom)
		out = append(out, ts.Aliases...)
		add(ts.Cause)
		add(ts.NextStep)
	}
	for _, wiring := range desc.Wiring {
		add(wiring.Part)
		out = append(out, wiring.Aliases...)
		add(wiring.UnplugFirst)
		add(wiring.SupplyVoltage)
		add(wiring.I2CAddress)
		add(wiring.AddressSelect)
		add(wiring.PullUps)
		for _, pin := range append(wiring.Pins, wiring.ChipSpecificPins...) {
			add(pin.SensorPin)
			add(pin.BoardPin)
			add(pin.Note)
		}
	}
	add(NoWiringAnswer)
	add(MuxPlanningAnswer)
	add((&NoWiringError{BoardType: "elegoo_esp32", Part: "unknown"}).Error())
	add((&IncompleteDescriptionError{BoardType: "elegoo_esp32", MissingPart: "pins"}).Error())
	add((&UnsupportedBoardTypeError{BoardType: "other"}).Error())
	add((&SymptomNotFoundError{BoardType: "elegoo_esp32", Symptom: "unknown"}).Error())
	return out
}

func requireElegooBoardDescription(t *testing.T) Description {
	t.Helper()
	desc, err := GetBoardDescription("elegoo_esp32")
	if err != nil {
		t.Fatalf("GetBoardDescription(elegoo_esp32): %v", err)
	}
	return desc
}

func TestBoardTypesListAndDescriptionLookup(t *testing.T) {
	types, err := ListBoardTypes()
	if err != nil {
		t.Fatalf("ListBoardTypes: %v", err)
	}
	if len(types) != 1 || types[0] != "elegoo_esp32" {
		t.Fatalf("ListBoardTypes = %v, want [elegoo_esp32]", types)
	}

	desc := requireElegooBoardDescription(t)
	if desc.Type != "elegoo_esp32" {
		t.Errorf("Type = %q", desc.Type)
	}
	if desc.Name != "Elegoo ESP32" {
		t.Errorf("Name = %q", desc.Name)
	}
	if len(desc.IdentifyingFeatures) == 0 {
		t.Error("no identifying features")
	}
	if len(desc.Pins) == 0 {
		t.Error("no pins")
	}
	if len(desc.ButtonLED) == 0 {
		t.Error("no button/LED guidance")
	}
	if len(desc.Modes) == 0 {
		t.Error("no modes guidance")
	}
	if len(desc.Flashing) == 0 {
		t.Error("no flashing guidance")
	}
	if len(desc.Provisioning) == 0 {
		t.Error("no provisioning guidance")
	}
	if len(desc.FirstReading) == 0 {
		t.Error("no first reading guidance")
	}
	if len(desc.Troubleshooting) == 0 {
		t.Error("no troubleshooting entries")
	}
}

func TestUnsupportedBoardTypeReturnsTypedErrorAndNoFacts(t *testing.T) {
	desc, err := GetBoardDescription("some_other_board")
	if err == nil {
		t.Fatal("want an error for an unsupported board type")
	}
	if !errors.Is(err, ErrUnsupportedBoardType) {
		t.Errorf("errors.Is(err, ErrUnsupportedBoardType) = false, err = %v", err)
	}
	var typed *UnsupportedBoardTypeError
	if !errors.As(err, &typed) {
		t.Errorf("error is not *UnsupportedBoardTypeError: %T", err)
	} else if typed.BoardType != "some_other_board" {
		t.Errorf("typed.BoardType = %q", typed.BoardType)
	}
	if desc.Name != "" || len(desc.IdentifyingFeatures) != 0 || len(desc.Pins) != 0 ||
		len(desc.ButtonLED) != 0 || len(desc.Modes) != 0 || len(desc.Flashing) != 0 ||
		len(desc.Provisioning) != 0 || len(desc.Troubleshooting) != 0 || len(desc.Wiring) != 0 {
		t.Errorf("unsupported board leaked another board's facts: %+v", desc)
	}

	if _, err := TroubleshootBoard("some_other_board", "no network"); !errors.Is(err, ErrUnsupportedBoardType) {
		t.Errorf("TroubleshootBoard on unsupported board err = %v, want ErrUnsupportedBoardType", err)
	}
}

func TestTroubleshootBoardCoversRequiredSymptoms(t *testing.T) {
	required := []string{
		"no network",
		"server unreachable",
		"server error",
		"code refused",
		"credential refused",
		"broker failure",
		"port not listed",
		"flash error",
		"LED pattern",
		"hotspot not visible",
		"sensor not detected",
		"sensor not reading",
	}
	for _, symptom := range required {
		entry, err := TroubleshootBoard("elegoo_esp32", symptom)
		if err != nil {
			t.Errorf("TroubleshootBoard(%q): %v", symptom, err)
			continue
		}
		if strings.TrimSpace(entry.Cause) == "" || strings.TrimSpace(entry.NextStep) == "" {
			t.Errorf("troubleshooting %q has empty cause or next step", symptom)
		}
	}

	if entry, err := TroubleshootBoard("elegoo_esp32", "  NO   NETWORK "); err != nil {
		t.Errorf("case/space-insensitive lookup failed: %v", err)
	} else if entry.Symptom != "no network" {
		t.Errorf("case/space-insensitive lookup matched %q", entry.Symptom)
	}
	if entry, err := TroubleshootBoard("elegoo_esp32", "Last connection failed: no network"); err != nil {
		t.Errorf("alias lookup failed: %v", err)
	} else if entry.Symptom != "no network" {
		t.Errorf("alias lookup matched %q", entry.Symptom)
	}

	if _, err := TroubleshootBoard("elegoo_esp32", "totally unknown symptom"); !errors.Is(err, ErrSymptomNotFound) {
		t.Errorf("unknown symptom err = %v, want ErrSymptomNotFound", err)
	} else {
		var typed *SymptomNotFoundError
		if !errors.As(err, &typed) {
			t.Errorf("unknown symptom error is not *SymptomNotFoundError: %T", err)
		}
	}
}

func TestNoNetworkListsEveryPossibilityWithoutClaimingOne(t *testing.T) {
	entry, err := TroubleshootBoard("elegoo_esp32", "no network")
	if err != nil {
		t.Fatalf("TroubleshootBoard(no network): %v", err)
	}
	text := strings.ToLower(entry.Cause + " " + entry.NextStep)
	for _, want := range []string{"password", "5 ghz", "out of range"} {
		if !strings.Contains(text, want) {
			t.Errorf("no network entry does not mention %q", want)
		}
	}
	if !strings.Contains(strings.ToLower(entry.Cause), "cannot say which") {
		t.Errorf("no network cause claims a single cause instead of saying it cannot tell: %q", entry.Cause)
	}
}

func TestLoadListsSecondDescriptionAddedAsData(t *testing.T) {
	fsys := fstest.MapFS{
		"elegoo_esp32.yaml": &fstest.MapFile{Data: []byte("type: elegoo_esp32\nname: Elegoo ESP32\n")},
		"second_board.yaml": &fstest.MapFile{Data: []byte("type: second_board\nname: Second Board\nidentifying_features:\n  - A blue board\n")},
	}
	catalog, err := Load(fsys)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	types := catalog.ListBoardTypes()
	if len(types) != 2 || types[0] != "elegoo_esp32" || types[1] != "second_board" {
		t.Fatalf("ListBoardTypes = %v, want sorted [elegoo_esp32 second_board]", types)
	}
	second, err := catalog.GetBoardDescription("second_board")
	if err != nil {
		t.Fatalf("GetBoardDescription(second_board): %v", err)
	}
	if second.Name != "Second Board" || len(second.IdentifyingFeatures) != 1 {
		t.Errorf("second board facts not served: %+v", second)
	}
}

func TestLoadRejectsMissingAndDuplicateTypes(t *testing.T) {
	if _, err := Load(fstest.MapFS{"a.yaml": &fstest.MapFile{Data: []byte("name: no type\n")}}); err == nil {
		t.Error("Load accepted a description with no type")
	}
	dup := fstest.MapFS{
		"a.yaml": &fstest.MapFile{Data: []byte("type: same\nname: A\n")},
		"b.yaml": &fstest.MapFile{Data: []byte("type: same\nname: B\n")},
	}
	if _, err := Load(dup); err == nil {
		t.Error("Load accepted duplicate board types")
	}
}

func TestReturnedContentHasNoRepositoryCommandsDeveloperToolsOrDatabases(t *testing.T) {
	desc := requireElegooBoardDescription(t)
	banned := regexp.MustCompile(`(?i)(` +
		`[a-z0-9_./-]+\.(go|yaml|yml|md|ts|tsx|json|bazel|py|sql|proto|sh)\b` +
		`|//|github\.com|/home/|readme|makefile|repository|\brepo\b` +
		`|\b(bazel|go build|go test|npm|pnpm|cargo|docker|kubectl|esptool|idf\.py|arduino|platformio|curl|wget|git|bash|shell|terminal|command[- ]line|ssh|vscode|vs code|serial monitor|psql|postgres|database|sql|sudo|script|cli|api|json|python|node)\b` +
		`)`)
	for _, text := range boardKnowledgeReturnedContent(desc) {
		if m := banned.FindString(text); m != "" {
			t.Errorf("returned content mentions developer-only reference %q: %q", m, text)
		}
	}
}

func TestEverythingHasCheckedStepsAndPlainStructure(t *testing.T) {
	desc := requireElegooBoardDescription(t)
	for _, entries := range [][]Entry{desc.ButtonLED, desc.Modes, desc.Flashing, desc.Provisioning, desc.FirstReading} {
		for _, entry := range entries {
			if strings.TrimSpace(entry.Title) == "" {
				t.Errorf("entry with empty title")
			}
			if len(entry.Steps) == 0 {
				t.Errorf("entry %q has no steps", entry.Title)
			}
			for i, step := range entry.Steps {
				if strings.TrimSpace(step.Do) == "" {
					t.Errorf("entry %q step %d has no instruction", entry.Title, i)
				}
				if strings.TrimSpace(step.Check) == "" {
					t.Errorf("entry %q step %d has no check naming what the user should see", entry.Title, i)
				}
			}
		}
	}
	for _, ts := range desc.Troubleshooting {
		if strings.TrimSpace(ts.Symptom) == "" || strings.TrimSpace(ts.Cause) == "" || strings.TrimSpace(ts.NextStep) == "" {
			t.Errorf("incomplete troubleshooting entry: %+v", ts)
		}
	}
}

func TestHotspotStepsAreGroupedBeforeThePhoneChangesNetwork(t *testing.T) {
	desc := requireElegooBoardDescription(t)
	var hotspot *Entry
	for i := range desc.Provisioning {
		if strings.Contains(strings.ToLower(desc.Provisioning[i].Title), "hotspot") {
			hotspot = &desc.Provisioning[i]
			break
		}
	}
	if hotspot == nil {
		t.Fatal("no provisioning entry for the board hotspot")
	}
	joined := strings.ToLower(boardKnowledgeEntryText(*hotspot))
	ordered := []string{
		"sticker password",
		"2.4 ghz",
		"enter provisioning mode",
		"join the wi-fi network named leaflab-<device id>",
		"enrolment code",
		"save",
		"rejoin your home wi-fi",
	}
	pos := 0
	for _, want := range ordered {
		idx := strings.Index(joined[pos:], want)
		if idx < 0 {
			t.Errorf("hotspot entry missing or out of order: %q", want)
			continue
		}
		pos += idx + len(want)
	}

	all := strings.ToLower(strings.Join(boardKnowledgeReturnedContent(desc), "\n"))
	if !strings.Contains(all, "10 minutes") || !strings.Contains(all, "30 minutes") {
		t.Errorf("provisioning timeouts (10 and 30 minutes) not stated in returned content")
	}
}

func TestWiringWithNoEntriesReturnsExplicitNoWiringAnswer(t *testing.T) {
	withoutWiring := Description{Type: "elegoo_esp32", Name: "Elegoo ESP32"}
	entries, answer := withoutWiring.WiringEntries()
	if entries != nil {
		t.Errorf("expected nil wiring entries, got %v", entries)
	}
	if answer != NoWiringAnswer || answer == "" {
		t.Errorf("WiringEntries answer = %q, want %q", answer, NoWiringAnswer)
	}
	if !strings.Contains(strings.ToLower(NoWiringAnswer), "no wiring") {
		t.Errorf("NoWiringAnswer does not say LeafLab has no wiring: %q", NoWiringAnswer)
	}

	withWiring := Description{Wiring: []WiringEntry{{Part: "SHT31-D"}}}
	entries, answer = withWiring.WiringEntries()
	if len(entries) != 1 || answer != "" {
		t.Errorf("wiring entries not representable: entries=%v answer=%q", entries, answer)
	}

	if strings.Contains(strings.ToLower(MuxPlanningAnswer), "layout:") || strings.Contains(strings.ToLower(MuxPlanningAnswer), "channel") {
		t.Errorf("multiplexer answer proposes a layout: %q", MuxPlanningAnswer)
	}
	lowerMux := strings.ToLower(MuxPlanningAnswer)
	if !strings.Contains(lowerMux, "plan_mux_wiring") {
		t.Errorf("MuxPlanningAnswer does not point at plan_mux_wiring: %q", MuxPlanningAnswer)
	}
	if !strings.Contains(lowerMux, "cannot yet plan one") || !strings.Contains(lowerMux, "not available") {
		t.Errorf("MuxPlanningAnswer does not keep the refusal conditional on plan_mux_wiring being unavailable: %q", MuxPlanningAnswer)
	}
}

func TestElegooFactsCoverRequirements(t *testing.T) {
	desc := requireElegooBoardDescription(t)
	all := boardKnowledgeReturnedContent(desc)
	text := strings.ToLower(strings.Join(all, "\n"))
	wants := []string{
		"gpio0", "gpio2", "gpio21", "gpio22",
		"within 5 seconds", "5 seconds or more", "reset or power", "download mode",
		"one short flash every 3 seconds", "even, fast blink", "double flash",
		"chrome or edge", "usb data cable", "driver",
		"routine re-flash", "new board", "re-enrol from scratch",
		"sticker password", "2.4 ghz", "leaflab-<device id>",
		"device credential", "all stored settings", "routine re-flash cannot solve",
		"192.168.4.1",
	}
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("Elegoo description is missing required fact %q", want)
		}
	}
}

func reEnrolGuidanceBlocks(desc Description) []string {
	var blocks []string
	for _, entries := range [][]Entry{desc.ButtonLED, desc.Modes, desc.Flashing, desc.Provisioning, desc.FirstReading} {
		for _, entry := range entries {
			blocks = append(blocks, boardKnowledgeEntryText(entry))
		}
	}
	for _, ts := range desc.Troubleshooting {
		blocks = append(blocks, ts.Symptom+"\n"+ts.Cause+"\n"+ts.NextStep)
	}
	return blocks
}

func TestEveryReEnrolSuggestionWarnsWhatItErasesAndOnlyAfterRoutineReflash(t *testing.T) {
	catalog, err := Default()
	if err != nil {
		t.Fatalf("Default: %v", err)
	}
	boardTypes := catalog.ListBoardTypes()
	if len(boardTypes) == 0 {
		t.Fatal("no board descriptions loaded")
	}
	mentions := 0
	lostStickerSeen := false
	for _, boardType := range boardTypes {
		desc, err := catalog.GetBoardDescription(boardType)
		if err != nil {
			t.Fatalf("GetBoardDescription(%s): %v", boardType, err)
		}
		for _, block := range reEnrolGuidanceBlocks(desc) {
			lower := strings.ToLower(block)
			if strings.Contains(lower, "sticker password was never saved") {
				lostStickerSeen = true
			}
			if !strings.Contains(lower, "re-enrol") && !strings.Contains(lower, "reenrol") {
				continue
			}
			mentions++
			for _, want := range []string{"erases", "device credential", "sticker password", "all stored settings", "routine re-flash", "cannot solve"} {
				if !strings.Contains(lower, want) {
					t.Errorf("%s re-enrol suggestion missing %q: %q", boardType, want, block)
				}
			}
			if !strings.Contains(lower, "keeps") {
				t.Errorf("%s re-enrol suggestion does not say a routine re-flash keeps the erased items: %q", boardType, block)
			}
		}
	}
	if mentions == 0 {
		t.Fatal("no re-enrol from scratch guidance found to check")
	}
	if !lostStickerSeen {
		t.Error("no lost sticker password guidance found to check")
	}
}

func TestFirstReadingNamesLeafLabPagesAndManualAdd(t *testing.T) {
	desc := requireElegooBoardDescription(t)
	if len(desc.FirstReading) == 0 {
		t.Fatal("no first reading guidance")
	}
	var first, manual *Entry
	for i := range desc.FirstReading {
		title := strings.ToLower(desc.FirstReading[i].Title)
		if strings.Contains(title, "first reading") && first == nil {
			first = &desc.FirstReading[i]
		}
		if strings.Contains(title, "add a sensor by hand") && manual == nil {
			manual = &desc.FirstReading[i]
		}
	}
	if first == nil {
		t.Fatal("no first reading guidance entry")
	}
	if manual == nil {
		t.Fatal("no manual add sensor guidance entry")
	}
	firstText := strings.ToLower(boardKnowledgeEntryText(*first))
	for _, want := range []string{
		"overview tab", "waiting for a first reading", "last 7 days", "last reading", "reporting badge", "history",
	} {
		if !strings.Contains(firstText, want) {
			t.Errorf("first reading guidance missing LeafLab page fact %q", want)
		}
	}
	manualText := strings.ToLower(boardKnowledgeEntryText(*manual))
	for _, want := range []string{
		"cannot make changes for you", "edit tab", "add a sensor chip", "chip type", "address list", "name box", "add chip", "multiplexer", "channel",
	} {
		if !strings.Contains(manualText, want) {
			t.Errorf("manual add sensor guidance missing LeafLab control fact %q", want)
		}
	}
	if !strings.Contains(manualText, "i2c address") {
		t.Error("manual add sensor guidance does not explain I2C address in plain words")
	}
}

func TestSensorTroubleshootingCoversCausesAndLeafLabConfirmation(t *testing.T) {
	wants := map[string][]string{
		"sensor not detected": {"channel", "address", "sda", "scl", "pull-up", "power cycle", "leaflab", "edit tab", "add chip", "overview", "reporting"},
		"sensor not reading":  {"channel", "address", "sda", "scl", "pull-up", "power cycle", "leaflab", "edit tab", "overview", "last reading", "reporting", "dash"},
	}
	aliases := map[string][]string{
		"sensor not detected": {"sensor missing", "new sensor not listed", "sensor missing behind multiplexer", "sensor not detected behind mux"},
		"sensor not reading":  {"dash instead of a value", "sensor not reading behind multiplexer", "sensor behind mux not reading"},
	}
	for symptom, words := range wants {
		entry, err := TroubleshootBoard("elegoo_esp32", symptom)
		if err != nil {
			t.Fatalf("TroubleshootBoard(%q): %v", symptom, err)
		}
		text := strings.ToLower(entry.Cause + " " + entry.NextStep)
		for _, want := range words {
			if !strings.Contains(text, want) {
				t.Errorf("%s guidance missing %q", symptom, want)
			}
		}
		for _, alias := range aliases[symptom] {
			got, err := TroubleshootBoard("elegoo_esp32", alias)
			if err != nil {
				t.Errorf("TroubleshootBoard(%q): %v", alias, err)
				continue
			}
			if got.Symptom != entry.Symptom {
				t.Errorf("TroubleshootBoard(%q) = %q, want %q", alias, got.Symptom, entry.Symptom)
			}
		}
	}
}

func TestSensorGuidanceExplainsTechnicalTermsInPlainWords(t *testing.T) {
	desc := requireElegooBoardDescription(t)
	notDetected, err := TroubleshootBoard("elegoo_esp32", "sensor not detected")
	if err != nil {
		t.Fatalf("TroubleshootBoard(sensor not detected): %v", err)
	}
	text := strings.ToLower(notDetected.Cause + " " + notDetected.NextStep)
	for _, pattern := range []string{`multiplexer \([^)]+\)`, `pull-up resistors \([^)]+\)`, `sda \(data\)`, `scl \(clock\)`} {
		if !regexp.MustCompile(pattern).MatchString(text) {
			t.Errorf("sensor not detected guidance does not explain %q in plain words: %q", pattern, text)
		}
	}
	notReading, err := TroubleshootBoard("elegoo_esp32", "sensor not reading")
	if err != nil {
		t.Fatalf("TroubleshootBoard(sensor not reading): %v", err)
	}
	if !regexp.MustCompile(`power cycle \([^)]+\)`).MatchString(strings.ToLower(notReading.Cause + " " + notReading.NextStep)) {
		t.Errorf("sensor not reading guidance does not explain power cycle in plain words: %q", notReading.Cause)
	}
	var firstReading []string
	for _, entry := range desc.FirstReading {
		firstReading = append(firstReading, strings.ToLower(boardKnowledgeEntryText(entry)))
	}
	joined := strings.Join(firstReading, "\n")
	for _, pattern := range []string{`multiplexer \([^)]+\)`, `i2c address`} {
		if !regexp.MustCompile(pattern).MatchString(joined) {
			t.Errorf("first reading guidance does not explain %q in plain words", pattern)
		}
	}
}

func TestReturnedContentNeverAsksForSecretsInConversation(t *testing.T) {
	desc := requireElegooBoardDescription(t)
	asking := regexp.MustCompile(`(?i)(` +
		`\b(conversation|chat|prompt)\b` +
		`|\b(tell|send|share|paste|type)\b[^.]{0,60}\b(wi-?fi password|sticker password|enrolment code|device credential)\b[^.]{0,40}\b(to me|here|in the chat|in the conversation|to the agent)\b` +
		`)`)
	for _, text := range boardKnowledgeReturnedContent(desc) {
		if m := asking.FindString(text); m != "" {
			t.Errorf("returned content asks for a secret in conversation (%q): %q", m, text)
		}
	}
}

func TestWiringLookupMatchesPartNamesAndAliases(t *testing.T) {
	cases := map[string]string{
		"SHT3x":        "SHT3x",
		"SHT31-D":      "SHT3x",
		"sht31_d":      "SHT3x",
		" GY-SHT31-D ": "SHT3x",
		"BH1750":       "BH1750",
		"GY-302":       "BH1750",
		"CCS811":       "CCS811",
		"CJMCU-811":    "CCS811",
		"TCA9548A":     "TCA9548A",
		"HW-617":       "TCA9548A",
	}
	for part, wantPart := range cases {
		entry, err := Wiring("elegoo_esp32", part)
		if err != nil {
			t.Errorf("Wiring(elegoo_esp32, %q): %v", part, err)
			continue
		}
		if entry.Part != wantPart {
			t.Errorf("Wiring(elegoo_esp32, %q).Part = %q, want %q", part, entry.Part, wantPart)
		}
	}
}

func TestWiringForUnknownPartReturnsTypedNoWiringErrorAndNoPins(t *testing.T) {
	entry, err := Wiring("elegoo_esp32", "Unknown Sensor")
	if err == nil {
		t.Fatal("want an error for a part with no wiring entry")
	}
	if !errors.Is(err, ErrNoWiring) {
		t.Errorf("errors.Is(err, ErrNoWiring) = false, err = %v", err)
	}
	var typed *NoWiringError
	if !errors.As(err, &typed) {
		t.Errorf("error is not *NoWiringError: %T", err)
	} else {
		if typed.BoardType != "elegoo_esp32" || typed.Part != "Unknown Sensor" {
			t.Errorf("typed error = %+v", typed)
		}
	}
	if !strings.Contains(err.Error(), "LeafLab has no wiring for this") {
		t.Errorf("error does not say LeafLab has no wiring: %q", err.Error())
	}
	if entry.Part != "" || len(entry.Pins) != 0 || len(entry.ChipSpecificPins) != 0 {
		t.Errorf("no-wiring error returned pin assignments: %+v", entry)
	}
}

func TestEveryWiringEntryHasRequiredFactsAndChipSpecificPins(t *testing.T) {
	desc := requireElegooBoardDescription(t)
	if err := Validate(desc); err != nil {
		t.Fatalf("Validate(elegoo_esp32): %v", err)
	}
	for _, entry := range desc.Wiring {
		if strings.TrimSpace(entry.Part) == "" {
			t.Errorf("wiring entry with empty part: %+v", entry)
		}
		if !strings.Contains(strings.ToLower(entry.UnplugFirst), "unplug") {
			t.Errorf("wiring %q does not tell the user to unplug first: %q", entry.Part, entry.UnplugFirst)
		}
		if strings.TrimSpace(entry.SupplyVoltage) == "" {
			t.Errorf("wiring %q has no supply voltage", entry.Part)
		}
		if len(entry.Pins) == 0 {
			t.Errorf("wiring %q has no pins", entry.Part)
		}
		for _, pin := range entry.Pins {
			if strings.TrimSpace(pin.SensorPin) == "" || strings.TrimSpace(pin.BoardPin) == "" {
				t.Errorf("wiring %q has a pin without sensor and board pin: %+v", entry.Part, pin)
			}
		}
		if strings.TrimSpace(entry.I2CAddress) == "" {
			t.Errorf("wiring %q has no I2C address", entry.Part)
		}
		if strings.TrimSpace(entry.AddressSelect) == "" {
			t.Errorf("wiring %q has no address-select guidance", entry.Part)
		}
		if !strings.Contains(strings.ToLower(entry.PullUps), "pull-up") {
			t.Errorf("wiring %q does not explain pull-ups: %q", entry.Part, entry.PullUps)
		}
	}

	ccs, err := Wiring("elegoo_esp32", "CCS811")
	if err != nil {
		t.Fatalf("Wiring(CCS811): %v", err)
	}
	foundWake := false
	for _, pin := range ccs.ChipSpecificPins {
		if strings.Contains(strings.ToUpper(pin.SensorPin), "WAKE") || strings.Contains(strings.ToUpper(pin.SensorPin), "WAK") {
			foundWake = pin.BoardPin != ""
		}
	}
	if !foundWake {
		t.Errorf("CCS811 wiring has no WAKE chip-specific pin: %+v", ccs.ChipSpecificPins)
	}
}

func TestRequiredWiringPartsDerivesFromChipEnumAndIncludesMux(t *testing.T) {
	got := map[string]bool{}
	for _, part := range RequiredWiringParts() {
		got[part] = true
	}
	if !got[MuxPart] {
		t.Errorf("RequiredWiringParts = %v, missing %s", RequiredWiringParts(), MuxPart)
	}
	for _, name := range configpb.ChipType_name {
		if name == "CHIP_TYPE_UNKNOWN" {
			continue
		}
		part := strings.TrimPrefix(name, "CHIP_TYPE_")
		if !got[part] {
			t.Errorf("RequiredWiringParts = %v, missing enum chip %q", RequiredWiringParts(), part)
		}
	}
	if len(RequiredWiringParts()) != len(configpb.ChipType_name)-1+1 {
		t.Errorf("RequiredWiringParts = %v, expected one part per known chip plus the mux", RequiredWiringParts())
	}
}

func TestValidateNamesBoardTypeAndEachMissingPart(t *testing.T) {
	base := requireElegooBoardDescription(t)

	stripped := []struct {
		missingPart string
		mutate      func(*Description)
	}{
		{"identifying features", func(d *Description) { d.IdentifyingFeatures = nil }},
		{"pins", func(d *Description) { d.Pins = nil }},
		{"button and LED behaviour", func(d *Description) { d.ButtonLED = nil }},
		{"flashing", func(d *Description) { d.Flashing = nil }},
		{"provisioning", func(d *Description) { d.Provisioning = nil }},
		{"first reading", func(d *Description) { d.FirstReading = nil }},
		{"troubleshooting", func(d *Description) { d.Troubleshooting = nil }},
	}
	for _, tc := range stripped {
		desc := base
		tc.mutate(&desc)
		err := Validate(desc)
		if err == nil {
			t.Errorf("Validate accepted a description missing %s", tc.missingPart)
			continue
		}
		if !errors.Is(err, ErrIncompleteDescription) {
			t.Errorf("missing %s error is not ErrIncompleteDescription: %v", tc.missingPart, err)
		}
		var typed *IncompleteDescriptionError
		if !errors.As(err, &typed) {
			t.Errorf("missing %s error is not *IncompleteDescriptionError: %T", tc.missingPart, err)
		} else if typed.BoardType != "elegoo_esp32" || typed.MissingPart != tc.missingPart {
			t.Errorf("typed error = %+v, want board elegoo_esp32 missing %q", typed, tc.missingPart)
		}
		if !strings.Contains(err.Error(), "elegoo_esp32") || !strings.Contains(err.Error(), tc.missingPart) {
			t.Errorf("error does not name board type and missing part: %q", err.Error())
		}
	}

	for _, part := range RequiredWiringParts() {
		wanted, ok := base.findWiring(part)
		if !ok {
			t.Fatalf("elegoo description has no wiring for required part %s", part)
		}
		desc := base
		desc.Wiring = nil
		for _, entry := range base.Wiring {
			if normalizePart(entry.Part) == normalizePart(wanted.Part) {
				continue
			}
			desc.Wiring = append(desc.Wiring, entry)
		}
		err := Validate(desc)
		if err == nil {
			t.Errorf("Validate accepted a description missing wiring for %s", part)
			continue
		}
		wantMissing := "wiring for " + part
		var typed *IncompleteDescriptionError
		if !errors.As(err, &typed) {
			t.Errorf("missing wiring %s error is not *IncompleteDescriptionError: %T", part, err)
		} else if typed.BoardType != "elegoo_esp32" || typed.MissingPart != wantMissing {
			t.Errorf("typed error = %+v, want board elegoo_esp32 missing %q", typed, wantMissing)
		}
		if !strings.Contains(err.Error(), "elegoo_esp32") || !strings.Contains(err.Error(), part) {
			t.Errorf("error does not name board type and missing part: %q", err.Error())
		}
	}
}

func TestSecondDescriptionFromTestDataServesItsOwnWiring(t *testing.T) {
	var b strings.Builder
	b.WriteString("type: second_board\nname: Second Board\n")
	b.WriteString("identifying_features:\n  - A green board with a round button\n")
	b.WriteString("pins:\n  - name: VIN\n    gpio: GPIO1\n    function: Power\n")
	b.WriteString("button_led:\n  - title: Button\n    steps:\n      - do: Press the button\n        check: The light blinks\n")
	b.WriteString("flashing:\n  - title: Flash\n    steps:\n      - do: Connect the board\n        check: The page shows the port\n")
	b.WriteString("provisioning:\n  - title: Setup\n    steps:\n      - do: Open the page\n        check: The page shows a code\n")
	b.WriteString("first_reading:\n  - title: Reading\n    steps:\n      - do: Open the board page\n        check: A value shows\n")
	b.WriteString("troubleshooting:\n  - symptom: no light\n    cause: power is off\n    next_step: plug it in\n")
	b.WriteString("wiring:\n")
	for i, part := range RequiredWiringParts() {
		aliases := ""
		if part == "SHT3X" {
			aliases = "    aliases:\n      - SHT31-D\n"
		}
		fmt.Fprintf(&b, "  - part: %s\n%s    unplug_first: Unplug the board's USB cable first.\n    supply_voltage: 3.3 V from the board's 3.3 V pin.\n    pins:\n      - sensor_pin: VIN\n        board_pin: 3.3V\n      - sensor_pin: SDA\n        board_pin: D21 (GPIO21)\n      - sensor_pin: SCL\n        board_pin: D22 (GPIO22)\n    i2c_address: 0x%02x on the second board\n    address_select: The ADDR pin sets the address.\n    pull_ups: SDA and SCL need a pull-up resistor.\n", part, aliases, 0x40+i)
	}

	catalog, err := Load(fstest.MapFS{
		"elegoo_esp32.yaml": &fstest.MapFile{Data: []byte("type: elegoo_esp32\nname: Elegoo ESP32\n")},
		"second_board.yaml": &fstest.MapFile{Data: []byte(b.String())},
	})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	types := catalog.ListBoardTypes()
	if len(types) != 2 || types[1] != "second_board" {
		t.Fatalf("ListBoardTypes = %v, want second_board listed", types)
	}
	desc, err := catalog.GetBoardDescription("second_board")
	if err != nil {
		t.Fatalf("GetBoardDescription(second_board): %v", err)
	}
	if err := Validate(desc); err != nil {
		t.Fatalf("Validate(second_board): %v", err)
	}
	entry, err := catalog.Wiring("second_board", "SHT31-D")
	if err != nil {
		t.Fatalf("catalog.Wiring(second_board, SHT31-D): %v", err)
	}
	if !strings.Contains(entry.I2CAddress, "0x41 on the second board") {
		t.Errorf("second board wiring did not serve its own facts: %+v", entry)
	}
}

func boardKnowledgeEntryText(e Entry) string {
	var parts []string
	parts = append(parts, e.Title, e.Summary)
	for _, s := range e.Steps {
		parts = append(parts, s.Do, s.Check)
	}
	return strings.Join(parts, "\n")
}
