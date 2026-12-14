package main

import (
	"encoding/json"
	"log"
	"net/http"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

const defaultBinaryEnv = "prod"

// binaryResolution is the JSON body of GET /binaries/{domain}/{app}.
type binaryResolution struct {
	Binary  string `json:"binary"`
	Version string `json:"version"`
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	URL     string `json:"url"`
	SHA256  string `json:"sha256"`
}

// handleBinaryResolve resolves the promoted version of <domain>/<app> for an
// os/arch/env to a download URL and SHA-256 (or the ?version= pin if given). Public: no credentials needed.
func (app *App) handleBinaryResolve(w http.ResponseWriter, r *http.Request) {
	binary := r.PathValue("domain") + "/" + r.PathValue("app")
	q := r.URL.Query()
	osName, arch := q.Get("os"), q.Get("arch")
	env := q.Get("env")
	if env == "" {
		env = defaultBinaryEnv
	}
	if osName == "" || arch == "" {
		http.Error(w, "os and arch query parameters are required", http.StatusBadRequest)
		return
	}
	if ver := q.Get("version"); ver != "" {
		// Explicit version pin: bypasses promotion, env is ignored.
		r, err := app.registry.Artifact.ResolveBinary(r.Context(), &pb.ResolveBinaryRequest{
			Binary: binary, Version: ver, Os: osName, Arch: arch,
		})
		if err != nil {
			writeBinaryError(w, err)
			return
		}
		writeJSON(w, binaryResolution{
			Binary: binary, Version: ver, OS: osName, Arch: arch,
			URL: r.GetDownloadUrl(), SHA256: r.GetSha256(),
		})
		return
	}
	resp, err := app.registry.Artifact.ResolvePromotedBinary(r.Context(), &pb.ResolvePromotedBinaryRequest{
		Binary: binary, Environment: env, Os: osName, Arch: arch,
	})
	if err != nil {
		writeBinaryError(w, err)
		return
	}
	writeJSON(w, binaryResolution{
		Binary: binary, Version: resp.GetVersion(), OS: osName, Arch: arch,
		URL: resp.GetDownloadUrl(), SHA256: resp.GetSha256(),
	})
}

// handleBinaryList lists every published binary, version, and platform.
func (app *App) handleBinaryList(w http.ResponseWriter, r *http.Request) {
	resp, err := app.registry.Artifact.ListBinaries(r.Context(), &pb.ListBinariesRequest{})
	if err != nil {
		writeBinaryError(w, err)
		return
	}
	type platform struct {
		OS     string `json:"os"`
		Arch   string `json:"arch"`
		SHA256 string `json:"sha256"`
	}
	type version struct {
		Version   string     `json:"version"`
		Platforms []platform `json:"platforms"`
	}
	type binary struct {
		Binary   string    `json:"binary"`
		Versions []version `json:"versions"`
	}
	out := struct {
		Binaries []binary `json:"binaries"`
	}{Binaries: []binary{}}
	for _, b := range resp.GetBinaries() {
		nb := binary{Binary: b.GetBinary(), Versions: []version{}}
		for _, v := range b.GetVersions() {
			nv := version{Version: v.GetVersion(), Platforms: []platform{}}
			for _, p := range v.GetPlatforms() {
				nv.Platforms = append(nv.Platforms, platform{OS: p.GetOs(), Arch: p.GetArch(), SHA256: p.GetSha256()})
			}
			nb.Versions = append(nb.Versions, nv)
		}
		out.Binaries = append(out.Binaries, nb)
	}
	writeJSON(w, out)
}

// writeBinaryError maps gRPC status to HTTP, passing the server's message
// (which names the missing binary/platform/environment) through.
func writeBinaryError(w http.ResponseWriter, err error) {
	st, _ := status.FromError(err)
	code := http.StatusBadGateway
	switch st.Code() {
	case codes.NotFound:
		code = http.StatusNotFound
	case codes.InvalidArgument:
		code = http.StatusBadRequest
	default:
		log.Printf("binary resolver: registry call failed: %v", err)
	}
	http.Error(w, st.Message(), code)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("binary resolver: encode response: %v", err)
	}
}
