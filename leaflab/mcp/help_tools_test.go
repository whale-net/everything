package main

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/boards"
)

var helpToolNames = []string{"list_board_types", "get_board_description", "get_wiring", "troubleshoot_board"}

func newHelpToolsSession(t *testing.T, catalog *boards.Catalog) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	srv := mcp.NewServer(Implementation, nil)
	registerHelpToolsWithCatalog(srv, catalog)

	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	serverSession, err := srv.Connect(ctx, serverTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = serverSession.Close() })

	client := mcp.NewClient(&mcp.Implementation{Name: "help-tools-test", Version: "0.1.0"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func helpToolsCall(t *testing.T, session *mcp.ClientSession, name, args string) (*mcp.CallToolResult, string) {
	t.Helper()
	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      name,
		Arguments: json.RawMessage(args),
	})
	require.NoError(t, err)
	var text strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text.WriteString(tc.Text)
		}
	}
	return res, text.String()
}

func helpToolsDecode[T any](t *testing.T, res *mcp.CallToolResult) T {
	t.Helper()
	var out T
	raw, err := json.Marshal(res.StructuredContent)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}

func helpToolsListedTypes(t *testing.T, session *mcp.ClientSession) []BoardTypeSummary {
	t.Helper()
	res, text := helpToolsCall(t, session, "list_board_types", `{}`)
	require.False(t, res.IsError, text)
	out := helpToolsDecode[ListBoardTypesOutput](t, res)
	require.NotEmpty(t, out.BoardTypes)
	return out.BoardTypes
}

func TestHelpTools_ListBoardTypesAndFullDescriptionsCoverEverySection(t *testing.T) {
	session := newHelpToolsSession(t, nil)
	listed := helpToolsListedTypes(t, session)
	require.Equal(t, []BoardTypeSummary{{BoardType: "elegoo_esp32", Name: "Elegoo ESP32"}}, listed)

	for _, boardType := range listed {
		res, text := helpToolsCall(t, session, "get_board_description",
			`{"board_type":"`+boardType.BoardType+`"}`)
		require.False(t, res.IsError, text)
		out := helpToolsDecode[GetBoardDescriptionOutput](t, res)

		assert.Equal(t, boardType.BoardType, out.BoardType)
		assert.Equal(t, boardType.Name, out.Name)
		assert.NotEmpty(t, out.IdentifyingFeatures, "identifying features")
		assert.NotEmpty(t, out.Pins, "pins")
		assert.NotEmpty(t, out.ButtonLED, "button/LED behaviour")
		assert.NotEmpty(t, out.Modes, "modes")
		assert.NotEmpty(t, out.Flashing, "flashing")
		assert.NotEmpty(t, out.Provisioning, "provisioning")
		assert.NotEmpty(t, out.FirstReading, "first reading")
		assert.NotEmpty(t, out.Troubleshooting, "troubleshooting")
		if len(out.Wiring) == 0 {
			assert.Equal(t, boards.NoWiringAnswer, out.WiringAnswer, "no-wiring answer")
			assert.Contains(t, strings.ToLower(out.WiringAnswer), "no wiring")
		}
		assert.NotEmpty(t, out.MuxPlanningAnswer, "multiplexer planning answer")
	}
}

func TestHelpTools_FirstReadingBoardGuidance(t *testing.T) {
	session := newHelpToolsSession(t, nil)

	fullRes, fullText := helpToolsCall(t, session, "get_board_description", `{"board_type":"elegoo_esp32"}`)
	require.False(t, fullRes.IsError, fullText)
	full := helpToolsDecode[GetBoardDescriptionOutput](t, fullRes)
	require.NotEmpty(t, full.FirstReading, "full description must include first_reading guidance")
	titles := make([]string, 0, len(full.FirstReading))
	for _, entry := range full.FirstReading {
		titles = append(titles, entry.Title)
	}
	assert.Contains(t, titles, "Check a first reading on LeafLab")
	assert.Contains(t, titles, "Add a sensor by hand on LeafLab")

	sectionRes, sectionText := helpToolsCall(t, session, "get_board_description",
		`{"board_type":"elegoo_esp32","section":"first_reading"}`)
	require.False(t, sectionRes.IsError, sectionText)
	section := helpToolsDecode[GetBoardDescriptionOutput](t, sectionRes)
	assert.Equal(t, full.FirstReading, section.FirstReading)
	assert.Empty(t, section.IdentifyingFeatures)
	assert.Empty(t, section.Pins)
	assert.Empty(t, section.Troubleshooting)
	assert.Empty(t, section.Wiring)
}

func TestHelpTools_SectionFilterAndWiringAnswers(t *testing.T) {
	session := newHelpToolsSession(t, nil)

	for _, boardType := range helpToolsListedTypes(t, session) {
		res, text := helpToolsCall(t, session, "get_board_description",
			`{"board_type":"`+boardType.BoardType+`","section":"wiring"}`)
		require.False(t, res.IsError, text)
		out := helpToolsDecode[GetBoardDescriptionOutput](t, res)

		assert.Empty(t, out.IdentifyingFeatures)
		assert.Empty(t, out.Pins)
		assert.Empty(t, out.ButtonLED)
		assert.Empty(t, out.Modes)
		assert.Empty(t, out.Flashing)
		assert.Empty(t, out.Provisioning)
		assert.Empty(t, out.FirstReading)
		assert.Empty(t, out.Troubleshooting)
		if len(out.Wiring) == 0 {
			assert.Equal(t, boards.NoWiringAnswer, out.WiringAnswer)
			assert.Contains(t, strings.ToLower(text), "no wiring")
			assert.NotContains(t, strings.ToLower(text), "gpio", "no-wiring section must not assign pins")
		}
		assert.NotEmpty(t, out.MuxPlanningAnswer)
		assert.Contains(t, strings.ToLower(out.MuxPlanningAnswer), "plan_mux_wiring")
		assert.Contains(t, strings.ToLower(out.MuxPlanningAnswer), "cannot yet plan one")
		assert.NotContains(t, strings.ToLower(out.MuxPlanningAnswer), "layout:")
		assert.NotContains(t, strings.ToLower(out.MuxPlanningAnswer), "channel")

		// Section names accept the tool's own spelling variants.
		aliasRes, aliasText := helpToolsCall(t, session, "get_board_description",
			`{"board_type":"`+boardType.BoardType+`","section":"Button LED"}`)
		require.False(t, aliasRes.IsError, aliasText)
		aliasOut := helpToolsDecode[GetBoardDescriptionOutput](t, aliasRes)
		assert.NotEmpty(t, aliasOut.ButtonLED)
		assert.Empty(t, aliasOut.Pins)
	}
}

func TestHelpTools_UnsupportedBoardTypeAndNoDefaultBoardType(t *testing.T) {
	session := newHelpToolsSession(t, nil)

	for _, tool := range []string{"get_board_description", "troubleshoot_board"} {
		args := `{"board_type":"some_other_board"`
		if tool == "troubleshoot_board" {
			args += `,"symptom":"no network"`
		}
		args += `}`
		res, text := helpToolsCall(t, session, tool, args)
		require.True(t, res.IsError, "%s must reject an unsupported type", tool)
		assert.Contains(t, strings.ToLower(text), "unsupported board type")
		assert.NotContains(t, strings.ToLower(text), "elegoo")
		assert.NotContains(t, strings.ToLower(text), "gpio")

		emptyArgs := `{"board_type":""`
		if tool == "troubleshoot_board" {
			emptyArgs += `,"symptom":"no network"`
		}
		emptyArgs += `}`
		emptyRes, emptyText := helpToolsCall(t, session, tool, emptyArgs)
		require.True(t, emptyRes.IsError, "%s must not default a missing board type", tool)
		assert.Contains(t, strings.ToLower(emptyText), "board_type is required")
		assert.NotContains(t, strings.ToLower(emptyText), "elegoo")

		omittedArgs := `{}`
		if tool == "troubleshoot_board" {
			omittedArgs = `{"symptom":"no network"}`
		}
		omittedRes, omittedText := helpToolsCall(t, session, tool, omittedArgs)
		require.True(t, omittedRes.IsError, "%s must not default an omitted board type", tool)
		assert.NotContains(t, strings.ToLower(omittedText), "elegoo")
	}

	res, text := helpToolsCall(t, session, "get_board_description", `{"board_type":"elegoo_esp32","section":"unknown_section"}`)
	require.True(t, res.IsError)
	assert.Contains(t, strings.ToLower(text), "unknown section")
	assert.Contains(t, text, "first_reading", "unknown-section error must list first_reading as a valid section")

	res, text = helpToolsCall(t, session, "troubleshoot_board", `{"board_type":"elegoo_esp32"}`)
	require.True(t, res.IsError)
	assert.Contains(t, strings.ToLower(text), "symptom")

	res, text = helpToolsCall(t, session, "troubleshoot_board", `{"board_type":"elegoo_esp32","symptom":""}`)
	require.True(t, res.IsError)
	assert.Contains(t, strings.ToLower(text), "symptom is required")

	res, text = helpToolsCall(t, session, "troubleshoot_board", `{"board_type":"elegoo_esp32","symptom":"totally unknown symptom"}`)
	require.True(t, res.IsError)
	assert.Contains(t, strings.ToLower(text), "no troubleshooting entry")
}

func TestHelpTools_EveryDescriptionHasPlainCheckedStepsAndToolSafety(t *testing.T) {
	session := newHelpToolsSession(t, nil)

	for _, boardType := range helpToolsListedTypes(t, session) {
		res, text := helpToolsCall(t, session, "get_board_description",
			`{"board_type":"`+boardType.BoardType+`"}`)
		require.False(t, res.IsError, text)
		out := helpToolsDecode[GetBoardDescriptionOutput](t, res)

		for _, entries := range [][]boards.Entry{out.ButtonLED, out.Modes, out.Flashing, out.Provisioning, out.FirstReading} {
			for _, entry := range entries {
				assert.NotEmpty(t, strings.TrimSpace(entry.Title))
				require.NotEmpty(t, entry.Steps, "entry %q has no checked steps", entry.Title)
				for _, step := range entry.Steps {
					assert.NotEmpty(t, strings.TrimSpace(step.Do), "entry %q step has no instruction", entry.Title)
					assert.NotEmpty(t, strings.TrimSpace(step.Check), "entry %q step has no check", entry.Title)
				}
			}
		}
		for _, ts := range out.Troubleshooting {
			assert.NotEmpty(t, strings.TrimSpace(ts.Symptom))
			assert.NotEmpty(t, strings.TrimSpace(ts.Cause))
			assert.NotEmpty(t, strings.TrimSpace(ts.NextStep))

			tr, trText := helpToolsCall(t, session, "troubleshoot_board",
				`{"board_type":"`+boardType.BoardType+`","symptom":`+mustJSON(t, ts.Symptom)+`}`)
			require.False(t, tr.IsError, trText)
			trOut := helpToolsDecode[TroubleshootBoardOutput](t, tr)
			assert.Equal(t, ts.Symptom, trOut.Symptom)
			assert.Equal(t, ts.Cause, trOut.Cause)
			assert.Equal(t, ts.NextStep, trOut.NextStep)
		}
	}

	listed, err := session.ListTools(context.Background(), &mcp.ListToolsParams{})
	require.NoError(t, err)
	byName := map[string]*mcp.Tool{}
	for _, tool := range listed.Tools {
		byName[tool.Name] = tool
	}
	for _, name := range helpToolNames {
		tool, ok := byName[name]
		require.True(t, ok, "help tool %s must be listed", name)
		assert.Contains(t, strings.ToLower(tool.Description), "one step and its check before the next",
			"tool %s description must tell the caller to give one checked step at a time", name)
	}
}

// TestHelpTools_ReturnedContentMentionsNoRepoBuildDevToolOrDatabase sweeps every
// type, section, symptom, alias and error the three help tools can return.
func TestHelpTools_ReturnedContentMentionsNoRepoBuildDevToolOrDatabase(t *testing.T) {
	session := newHelpToolsSession(t, nil)
	var all []string

	collect := func(res *mcp.CallToolResult) {
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				all = append(all, tc.Text)
			}
		}
		if res.StructuredContent != nil {
			raw, err := json.Marshal(res.StructuredContent)
			require.NoError(t, err)
			all = append(all, string(raw))
		}
	}

	listRes, listText := helpToolsCall(t, session, "list_board_types", `{}`)
	require.False(t, listRes.IsError, listText)
	collect(listRes)
	types := helpToolsListedTypes(t, session)

	for _, boardType := range types {
		bt := boardType.BoardType
		fullRes, fullText := helpToolsCall(t, session, "get_board_description", `{"board_type":"`+bt+`"}`)
		require.False(t, fullRes.IsError, fullText)
		collect(fullRes)
		full := helpToolsDecode[GetBoardDescriptionOutput](t, fullRes)

		for _, section := range helpSections {
			res, text := helpToolsCall(t, session, "get_board_description",
				`{"board_type":"`+bt+`","section":"`+section+`"}`)
			require.False(t, res.IsError, text)
			collect(res)
		}

		for _, args := range []string{
			`{}`,
			`{"board_type":"` + bt + `"}`,
			`{"board_type":"` + bt + `","part":""}`,
			`{"board_type":"` + bt + `","part":"totally unknown part"}`,
			`{"board_type":"` + bt + `","part":"TCA9548A layout"}`,
			`{"board_type":"unsupported_board","part":"SHT31-D"}`,
		} {
			res, _ := helpToolsCall(t, session, "get_wiring", args)
			collect(res)
		}

		for _, wiring := range full.Wiring {
			for _, part := range append([]string{wiring.Part}, wiring.Aliases...) {
				res, text := helpToolsCall(t, session, "get_wiring",
					`{"board_type":"`+bt+`","part":`+mustJSON(t, part)+`}`)
				require.False(t, res.IsError, text)
				collect(res)
			}
		}

		for _, ts := range full.Troubleshooting {
			for _, symptom := range append([]string{ts.Symptom}, ts.Aliases...) {
				res, text := helpToolsCall(t, session, "troubleshoot_board",
					`{"board_type":"`+bt+`","symptom":`+mustJSON(t, symptom)+`}`)
				require.False(t, res.IsError, text)
				collect(res)
			}
		}

		for _, args := range []string{
			`{}`,
			`{"board_type":""}`,
			`{"board_type":"` + bt + `","section":"bogus_section"}`,
			`{"board_type":"unsupported_board"}`,
		} {
			res, _ := helpToolsCall(t, session, "get_board_description", args)
			collect(res)
		}
		for _, args := range []string{
			`{}`,
			`{"board_type":"` + bt + `"}`,
			`{"board_type":"` + bt + `","symptom":"bogus symptom"}`,
			`{"board_type":"unsupported_board","symptom":"no network"}`,
		} {
			res, _ := helpToolsCall(t, session, "troubleshoot_board", args)
			collect(res)
		}
	}
	require.NotEmpty(t, all)

	banned := regexp.MustCompile(`(?i)(` +
		`[a-z0-9_./-]+\.(go|yaml|yml|md|ts|tsx|json|bazel|py|sql|proto|sh)\b` +
		`|//|github\.com|/home/|readme|makefile|repository|\brepo\b` +
		`|\b(bazel|go build|go test|npm|pnpm|cargo|docker|kubectl|esptool|idf\.py|arduino|platformio|curl|wget|git|bash|shell|terminal|command[- ]line|ssh|vscode|vs code|serial monitor|psql|postgres|database|sql|sudo|script|cli|python|node)\b` +
		`)`)
	for _, text := range all {
		if m := banned.FindString(text); m != "" {
			t.Errorf("help tool content mentions developer-only reference %q: %q", m, text)
		}
	}
}

// TestMuxPlanTool_ReturnedContentMentionsNoRepoBuildDevToolOrDatabase sweeps
// the plan_mux_wiring description, outputs and errors.
func TestMuxPlanTool_ReturnedContentMentionsNoRepoBuildDevToolOrDatabase(t *testing.T) {
	banned := regexp.MustCompile(`(?i)(` +
		`[a-z0-9_./-]+\.(go|yaml|yml|md|ts|tsx|json|bazel|py|sql|proto|sh)\b` +
		`|//|github\.com|/home/|readme|makefile|repository|\brepo\b` +
		`|\b(bazel|go build|go test|npm|pnpm|cargo|docker|kubectl|esptool|idf\.py|arduino|platformio|curl|wget|git|bash|shell|terminal|command[- ]line|ssh|vscode|vs code|serial monitor|psql|postgres|database|sql|sudo|script|cli|python|node)\b` +
		`)`)
	var all []string
	collect := func(res *mcp.CallToolResult) {
		if res == nil {
			return
		}
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				all = append(all, tc.Text)
			}
		}
		if res.StructuredContent != nil {
			raw, err := json.Marshal(res.StructuredContent)
			require.NoError(t, err)
			all = append(all, string(raw))
		}
	}

	addr := uint32(68)
	conn := &toolRPCConn{resp: &leaflabapipb.GetBoardDetailResponse{
		BoardId: 3,
		Sensors: []*leaflabapipb.SensorDetail{{SensorId: 4, SensorName: "air", I2CAddress: &addr}},
	}}
	session := newToolRPCSession(t, conn, false)
	listed, err := session.ListTools(context.Background(), &mcp.ListToolsParams{})
	require.NoError(t, err)
	found := false
	for _, tool := range listed.Tools {
		if tool.Name == "plan_mux_wiring" {
			found = true
			all = append(all, tool.Description)
		}
	}
	require.True(t, found, "plan_mux_wiring must be registered")
	for _, args := range []string{
		`{"board_id":3,"board_type":"elegoo_esp32","parts":["SHT31-D","BH1750"]}`,
		`{"board_id":3,"board_type":"elegoo_esp32","parts":["Unknown Sensor"]}`,
		`{"board_id":3,"board_type":"unsupported_board","parts":["SHT31-D"]}`,
		`{}`,
		`{"board_id":3,"board_type":"elegoo_esp32","parts":[]}`,
	} {
		res, _ := toolRPCCallTool(t, session, "plan_mux_wiring", args)
		collect(res)
	}

	// A full board that cannot take more sensors returns a cannot-fit error.
	full := &leaflabapipb.GetBoardDetailResponse{BoardId: 3}
	for i := 0; i < 16; i++ {
		a := uint32(0x10 + i)
		full.Sensors = append(full.Sensors, &leaflabapipb.SensorDetail{
			SensorId: int64(100 + i), SensorName: "s", I2CAddress: &a,
		})
	}
	fullSession := newToolRPCSession(t, &toolRPCConn{resp: full}, false)
	res, _ := toolRPCCallTool(t, fullSession, "plan_mux_wiring",
		`{"board_id":3,"board_type":"elegoo_esp32","parts":["SHT31-D"]}`)
	require.True(t, res.IsError)
	collect(res)
	res, _ = toolRPCCallTool(t, fullSession, "plan_mux_wiring", `{"board_id":3,"board_type":"elegoo_esp32"}`)
	collect(res)

	require.NotEmpty(t, all)
	for _, text := range all {
		if m := banned.FindString(text); m != "" {
			t.Errorf("mux plan tool content mentions developer-only reference %q: %q", m, text)
		}
	}
}

func TestHelpTools_AddingDescriptionFileListsItWithoutToolCodeChange(t *testing.T) {
	catalog, err := boards.Load(fstest.MapFS{
		"elegoo_esp32.yaml": &fstest.MapFile{Data: []byte("type: elegoo_esp32\nname: Elegoo ESP32\n")},
		"second_board.yaml": &fstest.MapFile{Data: []byte("type: second_board\nname: Second Board\nidentifying_features:\n  - A blue board\n")},
	})
	require.NoError(t, err)
	session := newHelpToolsSession(t, catalog)

	listed := helpToolsListedTypes(t, session)
	assert.Equal(t, []BoardTypeSummary{
		{BoardType: "elegoo_esp32", Name: "Elegoo ESP32"},
		{BoardType: "second_board", Name: "Second Board"},
	}, listed)

	res, text := helpToolsCall(t, session, "get_board_description", `{"board_type":"second_board"}`)
	require.False(t, res.IsError, text)
	out := helpToolsDecode[GetBoardDescriptionOutput](t, res)
	assert.Equal(t, "Second Board", out.Name)
	assert.Equal(t, []string{"A blue board"}, out.IdentifyingFeatures)
}

func TestHelpTools_GetWiringServesAliasFactsAndExplicitFallbacks(t *testing.T) {
	session := newHelpToolsSession(t, nil)

	res, text := helpToolsCall(t, session, "get_wiring", `{"board_type":"elegoo_esp32","part":"SHT31-D"}`)
	require.False(t, res.IsError, text)
	out := helpToolsDecode[GetWiringOutput](t, res)
	require.NotNil(t, out.Wiring, text)
	assert.Equal(t, "SHT3x", out.Part)
	assert.NotEmpty(t, out.Wiring.UnplugFirst)
	assert.Contains(t, strings.ToLower(out.Wiring.UnplugFirst), "unplug")
	assert.NotEmpty(t, out.Wiring.SupplyVoltage)
	require.NotEmpty(t, out.Wiring.Pins)
	pins := map[string]string{}
	for _, pin := range out.Wiring.Pins {
		pins[pin.SensorPin] = pin.BoardPin
	}
	assert.NotEmpty(t, pins["SDA"])
	assert.NotEmpty(t, pins["SCL"])
	assert.NotEmpty(t, out.Wiring.I2CAddress)
	assert.NotEmpty(t, out.Wiring.AddressSelect)
	assert.NotEmpty(t, out.Wiring.PullUps)
	assert.Empty(t, out.WiringAnswer)
	assert.Empty(t, out.MuxPlanningAnswer)

	ccsRes, ccsText := helpToolsCall(t, session, "get_wiring", `{"board_type":"elegoo_esp32","part":"CCS811"}`)
	require.False(t, ccsRes.IsError, ccsText)
	ccs := helpToolsDecode[GetWiringOutput](t, ccsRes)
	require.NotNil(t, ccs.Wiring)
	assert.NotEmpty(t, ccs.Wiring.ChipSpecificPins, "CCS811 wiring must carry its WAKE pin")

	// A part with no wiring entry says LeafLab has no wiring and assigns no pins.
	unknownRes, unknownText := helpToolsCall(t, session, "get_wiring", `{"board_type":"elegoo_esp32","part":"Unknown Sensor"}`)
	require.False(t, unknownRes.IsError, unknownText)
	unknown := helpToolsDecode[GetWiringOutput](t, unknownRes)
	assert.Nil(t, unknown.Wiring)
	assert.Equal(t, boards.NoWiringAnswer, unknown.WiringAnswer)
	assert.Contains(t, strings.ToLower(unknownText), "no wiring")
	assert.NotContains(t, strings.ToLower(unknownText), "gpio", "no-wiring answer must not assign pins")

	// A multiplexer layout request points at plan_mux_wiring and keeps the
	// refusal when that tool is unavailable, with no layout proposed.
	muxRes, muxText := helpToolsCall(t, session, "get_wiring", `{"board_type":"elegoo_esp32","part":"TCA9548A layout for SHT31-D and BH1750"}`)
	require.False(t, muxRes.IsError, muxText)
	mux := helpToolsDecode[GetWiringOutput](t, muxRes)
	assert.Nil(t, mux.Wiring)
	assert.Equal(t, boards.MuxPlanningAnswer, mux.MuxPlanningAnswer)
	assert.Contains(t, strings.ToLower(muxText), "plan_mux_wiring")
	assert.Contains(t, strings.ToLower(muxText), "cannot yet plan one")
	assert.NotContains(t, strings.ToLower(muxText), "channel", "must not propose channels")

	for _, args := range []string{
		`{"board_type":"elegoo_esp32","part":""}`,
		`{"board_type":"elegoo_esp32"}`,
		`{"part":"SHT31-D"}`,
		`{"board_type":"","part":"SHT31-D"}`,
	} {
		badRes, badText := helpToolsCall(t, session, "get_wiring", args)
		assert.True(t, badRes.IsError, "get_wiring must reject %s", args)
		assert.NotContains(t, strings.ToLower(badText), "gpio")
	}

	unsupportedRes, unsupportedText := helpToolsCall(t, session, "get_wiring", `{"board_type":"some_other_board","part":"SHT31-D"}`)
	require.True(t, unsupportedRes.IsError)
	assert.Contains(t, strings.ToLower(unsupportedText), "unsupported board type")
	assert.NotContains(t, strings.ToLower(unsupportedText), "elegoo")
	assert.NotContains(t, strings.ToLower(unsupportedText), "gpio")
}

func TestHelpTools_GetWiringServesSecondDescriptionAddedAsData(t *testing.T) {
	catalog, err := boards.Load(fstest.MapFS{
		"elegoo_esp32.yaml": &fstest.MapFile{Data: []byte("type: elegoo_esp32\nname: Elegoo ESP32\n")},
		"second_board.yaml": &fstest.MapFile{Data: []byte("type: second_board\nname: Second Board\nidentifying_features:\n  - A blue board\nwiring:\n  - part: SHT3x\n    aliases:\n      - SHT31-D\n    unplug_first: Unplug the board first.\n    supply_voltage: 5 V from the board's 5 V pin.\n    pins:\n      - sensor_pin: VCC\n        board_pin: 5V\n    i2c_address: 0x44 on the second board\n    address_select: Join ADDR to GND for 0x44.\n    pull_ups: SDA and SCL need a pull-up resistor.\n")},
	})
	require.NoError(t, err)
	session := newHelpToolsSession(t, catalog)

	res, text := helpToolsCall(t, session, "get_wiring", `{"board_type":"second_board","part":"SHT31-D"}`)
	require.False(t, res.IsError, text)
	out := helpToolsDecode[GetWiringOutput](t, res)
	require.NotNil(t, out.Wiring)
	assert.Equal(t, "0x44 on the second board", out.Wiring.I2CAddress)
	assert.NotEqual(t, "D21 (GPIO21)", out.Wiring.Pins[0].BoardPin)
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return string(raw)
}
