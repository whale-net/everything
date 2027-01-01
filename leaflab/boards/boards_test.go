package boards

import (
	"errors"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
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
	for _, entries := range [][]Entry{desc.ButtonLED, desc.Modes, desc.Flashing, desc.Provisioning} {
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
	for _, entries := range [][]Entry{desc.ButtonLED, desc.Modes, desc.Flashing, desc.Provisioning} {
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
	desc := requireElegooBoardDescription(t)
	if len(desc.Wiring) != 0 {
		t.Fatalf("M14a elegoo description should have no wiring entries, got %d", len(desc.Wiring))
	}
	entries, answer := desc.WiringEntries()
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
	if !strings.Contains(strings.ToLower(MuxPlanningAnswer), "not yet offered") {
		t.Errorf("MuxPlanningAnswer does not say it is not yet offered: %q", MuxPlanningAnswer)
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

func boardKnowledgeEntryText(e Entry) string {
	var parts []string
	parts = append(parts, e.Title, e.Summary)
	for _, s := range e.Steps {
		parts = append(parts, s.Do, s.Check)
	}
	return strings.Join(parts, "\n")
}
