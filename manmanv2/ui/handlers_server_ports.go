package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// A host's network (public address and allowed host-port ranges) is edited
// as one draft on the Servers page under the shared editor save safety:
// the draft posts whole, a save over a newer saved network is refused, and
// a range set that would drop a port in use blocks Save.

// parsePortRangeInput validates the start/end/protocol form trio.
// Returns (range, "") on success or (nil, message) on invalid input.
func parsePortRangeInput(startStr, endStr, protocol string) (*manmanpb.PortRange, string) {
	start, err1 := strconv.ParseInt(strings.TrimSpace(startStr), 10, 32)
	end, err2 := strconv.ParseInt(strings.TrimSpace(endStr), 10, 32)
	if err1 != nil || err2 != nil {
		return nil, "Start and end ports must be numbers."
	}
	if start < 1 || start > 65535 || end < 1 || end > 65535 {
		return nil, "Ports must be between 1 and 65535."
	}
	if end < start {
		return nil, fmt.Sprintf("End port %d must be greater than or equal to start port %d.", end, start)
	}
	proto := strings.ToUpper(strings.TrimSpace(protocol))
	if proto != "TCP" && proto != "UDP" {
		return nil, "Protocol must be TCP or UDP."
	}
	return &manmanpb.PortRange{Start: int32(start), End: int32(end), Protocol: proto}, ""
}

// serverNetworkState is a host's saved network plus the ports in use on it.
type serverNetworkState struct {
	serverID int64
	address  string
	ranges   []*manmanpb.PortRange
	inUse    []pages.InUsePort
}

// serverNetworkState reads the saved network of a host already loaded for
// the Servers page.
func (app *App) serverNetworkState(_ context.Context, host *pages.InfrastructureHost) *serverNetworkState {
	return &serverNetworkState{
		serverID: host.Server.GetServerId(),
		address:  host.Server.GetHostPublicAddress(),
		ranges:   host.Server.GetAllowedPortRanges(),
		inUse:    pages.HostInUsePorts(host),
	}
}

// loadServerNetworkState fetches a host's saved network and in-use ports.
func (app *App) loadServerNetworkState(ctx context.Context, serverID int64) (*serverNetworkState, error) {
	resp, err := app.grpc.GetAPI().GetServer(ctx, &manmanpb.GetServerRequest{ServerId: serverID})
	if err != nil {
		return nil, err
	}
	if resp.GetServer() == nil {
		return nil, fmt.Errorf("server %d not found", serverID)
	}
	host := &pages.InfrastructureHost{Server: resp.GetServer()}
	if ports, err := app.grpc.GetAPI().ListAllocatedPorts(ctx, &manmanpb.ListAllocatedPortsRequest{ServerId: serverID}); err != nil {
		log.Printf("WARNING: servers: network: list allocated ports for server %d: %v", serverID, err)
	} else {
		host.AllocatedPorts = ports.GetPorts()
	}
	if sgcs, err := app.grpc.ListServerGameConfigs(ctx, serverID); err != nil {
		log.Printf("WARNING: servers: network: list deployments for server %d: %v", serverID, err)
	} else {
		for _, sgc := range sgcs {
			host.Deployments = append(host.Deployments, pages.HostDeployment{ID: sgc.GetServerGameConfigId(), Ports: sgc.GetPortBindings()})
		}
	}
	return app.serverNetworkState(ctx, host), nil
}

// serverNetworkDraft is the posted network.
type serverNetworkDraft struct {
	address string
	ranges  []pages.PortRangeDraft
	base    string
}

func parseServerNetworkDraft(form url.Values) serverNetworkDraft {
	d := serverNetworkDraft{
		address: strings.TrimSpace(form.Get(pages.ServerNetworkAddressField)),
		base:    form.Get(pages.ServerNetworkBaseField),
	}
	for _, i := range postedIndices(form, "ranges") {
		d.ranges = append(d.ranges, pages.PortRangeDraft{
			Start:    strings.TrimSpace(form.Get(pages.ServerNetworkRangeField(i, "start"))),
			End:      strings.TrimSpace(form.Get(pages.ServerNetworkRangeField(i, "end"))),
			Protocol: strings.ToUpper(strings.TrimSpace(form.Get(pages.ServerNetworkRangeField(i, "protocol")))),
		})
	}
	return d
}

func rangeDrafts(ranges []*manmanpb.PortRange) []pages.PortRangeDraft {
	out := make([]pages.PortRangeDraft, 0, len(ranges))
	for _, r := range ranges {
		out = append(out, pages.PortRangeDraft{
			Start:    strconv.Itoa(int(r.GetStart())),
			End:      strconv.Itoa(int(r.GetEnd())),
			Protocol: strings.ToUpper(r.GetProtocol()),
		})
	}
	return out
}

// networkFingerprint identifies a saved network, so a draft loaded before
// someone else's save is refused instead of overwriting it.
func networkFingerprint(address string, ranges []*manmanpb.PortRange) string {
	keys := make([]string, 0, len(ranges))
	for _, r := range ranges {
		keys = append(keys, fmt.Sprintf("%d-%d/%s", r.GetStart(), r.GetEnd(), strings.ToUpper(r.GetProtocol())))
	}
	sort.Strings(keys)
	sum := sha256.Sum256([]byte(address + "\n" + strings.Join(keys, ",")))
	return hex.EncodeToString(sum[:8])
}

func (st *serverNetworkState) frame() components.EditorFrameData {
	target := pages.ServerNetworkURL(st.serverID)
	return components.EditorFrameData{
		Scope:      fmt.Sprintf("server:%d:network", st.serverID),
		SaveURL:    target,
		DiscardURL: target,
	}
}

// form is the clean editor for the saved network.
func (st *serverNetworkState) form() pages.ServerNetworkForm {
	return pages.ServerNetworkForm{
		ServerID:   st.serverID,
		Frame:      st.frame(),
		Base:       networkFingerprint(st.address, st.ranges),
		Address:    st.address,
		Ranges:     rangeDrafts(st.ranges),
		PortsLabel: pages.PortsInUseLabel(st.ranges, st.inUse),
	}
}

// validate checks a draft's ranges: each parses, none repeats, and together
// they still cover every port in use. Valid drafts return their ranges.
func (st *serverNetworkState) validate(d *serverNetworkDraft) ([]*manmanpb.PortRange, string) {
	ranges := make([]*manmanpb.PortRange, 0, len(d.ranges))
	seen := map[string]bool{}
	invalid := false
	for i := range d.ranges {
		r, msg := parsePortRangeInput(d.ranges[i].Start, d.ranges[i].End, d.ranges[i].Protocol)
		if msg == "" {
			key := fmt.Sprintf("%d-%d/%s", r.Start, r.End, r.Protocol)
			if seen[key] {
				msg = fmt.Sprintf("Range %s is listed twice.", key)
			}
			seen[key] = true
		}
		d.ranges[i].Error = msg
		if msg != "" {
			invalid = true
			continue
		}
		ranges = append(ranges, r)
	}
	if invalid {
		return nil, "Fix the highlighted ranges."
	}
	if len(ranges) == 0 {
		// No ranges leaves host-port assignment unconstrained.
		return ranges, ""
	}
	var dropped []string
	for _, p := range st.inUse {
		if !pages.PortInRanges(p, ranges) {
			dropped = append(dropped, fmt.Sprintf("%d/%s", p.Port, strings.ToLower(p.Protocol)))
		}
	}
	if len(dropped) > 0 {
		sort.Strings(dropped)
		return nil, fmt.Sprintf("These ranges drop %s, which a deployment on this host uses. Keep a range covering it.", strings.Join(dropped, ", "))
	}
	return ranges, ""
}

// changes counts the draft's differences from the saved network: the
// address, and each range added or removed.
func (st *serverNetworkState) changes(d serverNetworkDraft) int {
	n := 0
	if d.address != st.address {
		n++
	}
	saved := map[string]int{}
	for _, r := range rangeDrafts(st.ranges) {
		saved[r.Label()]++
	}
	for _, r := range d.ranges {
		if saved[r.Label()] > 0 {
			saved[r.Label()]--
			continue
		}
		n++
	}
	for _, left := range saved {
		n += left
	}
	return n
}

// view renders a draft with its state, inline errors and capacity line.
func (st *serverNetworkState) view(d serverNetworkDraft, rangesErr string) pages.ServerNetworkForm {
	f := st.form()
	f.Base = d.base
	f.Address = d.address
	f.Ranges = d.ranges
	f.RangesError = rangesErr
	f.Frame.Changes = st.changes(d)
	f.EditRanges = rangesErr != "" || !sameRangeDrafts(rangeDrafts(st.ranges), d.ranges)
	var valid []*manmanpb.PortRange
	for _, r := range d.ranges {
		if pr, msg := parsePortRangeInput(r.Start, r.End, r.Protocol); msg == "" {
			valid = append(valid, pr)
		}
	}
	f.PortsLabel = pages.PortsInUseLabel(valid, st.inUse)
	switch {
	case rangesErr != "":
		f.Frame.State = components.EditorInvalid
		f.Frame.Errors = []components.FieldError{{Field: "ranges", Message: rangesErr}}
	case f.Frame.Changes > 0:
		f.Frame.State = components.EditorDirty
	}
	return f
}

func sameRangeDrafts(a, b []pages.PortRangeDraft) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Label() != b[i].Label() {
			return false
		}
	}
	return true
}

const staleNetworkMessage = "Someone else changed this host's network since you loaded it. Your draft is kept; Discard to load the current values."

// handleServerNetwork serves /infrastructure/{id}/network: GET renders the
// saved editor (Discard), POST applies a range op or saves the whole draft.
func (app *App) handleServerNetwork(w http.ResponseWriter, r *http.Request, serverID int64) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		writeHTMXError(w, r, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	ctx := r.Context()
	st, err := app.loadServerNetworkState(ctx, serverID)
	if err != nil {
		log.Printf("ERROR: servers: network: load server %d: %v", serverID, err)
		writeEditorLoadError(w, r, "Could not load this host's network. Your draft is still on screen; try again.")
		return
	}
	if r.Method == http.MethodGet {
		writeServerNetworkForm(w, r, st.form())
		return
	}
	if err := r.ParseForm(); err != nil {
		writeEditorToastError(w, r, http.StatusBadRequest, "The draft could not be read. Your edits are still on screen.")
		return
	}

	d := parseServerNetworkDraft(r.PostForm)
	if op, ok := components.ParseListOp(r.PostForm.Get(components.EditorOpField)); ok && op.List == pages.ServerNetworkRangeList {
		d.ranges, _ = components.ApplyListOp(d.ranges, op, func() pages.PortRangeDraft { return pages.PortRangeDraft{Protocol: "UDP"} })
		_, rangesErr := st.validate(&d)
		if op.Kind == components.ListOpAdd {
			// A fresh empty row is not an error until Save.
			rangesErr = ""
			d.ranges[len(d.ranges)-1].Error = ""
		}
		f := st.view(d, rangesErr)
		f.EditRanges = true
		writeServerNetworkForm(w, r, f)
		return
	}

	ranges, rangesErr := st.validate(&d)
	if rangesErr != "" {
		renderFormWithErrors(w, r, pages.ServerNetworkEditor(st.view(d, rangesErr)), rangesErr)
		return
	}
	if d.base != networkFingerprint(st.address, st.ranges) {
		f := st.view(d, "")
		f.Frame = editorFailedFrame(f.Frame, staleNetworkMessage)
		renderFormWithErrors(w, r, pages.ServerNetworkEditor(f), staleNetworkMessage)
		return
	}
	if st.changes(d) == 0 {
		writeServerNetworkForm(w, r, st.form())
		return
	}
	if err := app.saveServerNetwork(ctx, st, d.address, ranges); err != nil {
		log.Printf("WARNING: servers: network: save server %d: %v", serverID, err)
		msg := actionErrorMessage(err, "save this host's network")
		var partial *partialNetworkSaveError
		if errors.As(err, &partial) {
			// The ranges are saved: rebase the draft on them so only the
			// address is left unsaved and Save again finishes it.
			st.ranges = ranges
			d.base = networkFingerprint(st.address, st.ranges)
			f := st.view(d, "")
			f.Frame.Warnings = []string{partialNetworkSaveMessage}
			renderFormWithErrors(w, r, pages.ServerNetworkEditor(f), partialNetworkSaveMessage)
			return
		}
		f := st.view(d, "")
		f.Frame = editorFailedFrame(f.Frame, msg)
		renderFormWithErrors(w, r, pages.ServerNetworkEditor(f), msg)
		return
	}
	log.Printf("INFO: saved network for server %d (%d ranges)", serverID, len(ranges))
	st.address, st.ranges = d.address, ranges
	setToast(w, toastSuccess, "Saved this host's network. New sessions use it.")
	writeServerNetworkForm(w, r, st.form())
}

// partialNetworkSaveError is an address write that failed after the ranges
// were written and could not be rolled back.
type partialNetworkSaveError struct{ err error }

func (e *partialNetworkSaveError) Error() string { return e.err.Error() }
func (e *partialNetworkSaveError) Unwrap() error { return e.err }

const partialNetworkSaveMessage = "The port ranges were saved but the public address was not. Discard to load the saved values, then set the address again."

// saveServerNetwork writes the ranges, then the address, skipping whichever
// is unchanged. A failed address write restores the old ranges, so the save
// lands whole or not at all.
func (app *App) saveServerNetwork(ctx context.Context, st *serverNetworkState, address string, ranges []*manmanpb.PortRange) error {
	rangesWritten := false
	if networkFingerprint("", ranges) != networkFingerprint("", st.ranges) {
		if _, err := app.grpc.GetAPI().UpdateServerAllowedPortRanges(ctx, &manmanpb.UpdateServerAllowedPortRangesRequest{
			ServerId: st.serverID,
			Ranges:   ranges,
		}); err != nil {
			return fmt.Errorf("update allowed port ranges: %w", err)
		}
		rangesWritten = true
	}
	if address != st.address {
		// The field mask is always sent so an empty address clears it.
		if _, err := app.grpc.GetAPI().UpdateServer(ctx, &manmanpb.UpdateServerRequest{
			ServerId:          st.serverID,
			HostPublicAddress: address,
			UpdatePaths:       []string{"host_public_address"},
		}); err != nil {
			err = fmt.Errorf("update public address: %w", err)
			if !rangesWritten {
				return err
			}
			if _, rbErr := app.grpc.GetAPI().UpdateServerAllowedPortRanges(ctx, &manmanpb.UpdateServerAllowedPortRangesRequest{
				ServerId: st.serverID,
				Ranges:   st.ranges,
			}); rbErr != nil {
				log.Printf("ERROR: servers: network: server %d ranges saved but address failed (%v); restoring ranges failed: %v", st.serverID, err, rbErr)
				return &partialNetworkSaveError{err: err}
			}
			log.Printf("WARNING: servers: network: server %d address save failed; restored previous ranges", st.serverID)
			return err
		}
	}
	return nil
}

// writeServerNetworkForm writes the network editor alone, 200.
func writeServerNetworkForm(w http.ResponseWriter, r *http.Request, f pages.ServerNetworkForm) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := pages.ServerNetworkEditor(f).Render(r.Context(), w); err != nil {
		log.Printf("ERROR: servers: render network editor: %v", err)
	}
}
