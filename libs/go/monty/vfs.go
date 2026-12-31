package monty

import (
	"context"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"

	pb "github.com/whale-net/everything/libs/go/monty/protos"
)

const (
	// DefaultInputMount is the default read-only virtual mount prefix.
	DefaultInputMount = "/in"
	// DefaultOutputMount is the default writable virtual mount prefix.
	DefaultOutputMount = "/out"
	// DefaultMaxFileBytes is the default per-file cap for output writes (16 MiB).
	DefaultMaxFileBytes = 16 << 20
	// DefaultMaxTotalBytes is the default aggregate cap for output writes (64 MiB).
	DefaultMaxTotalBytes = 64 << 20
)

var (
	// ErrReadOnly is returned when a mutating OS call targets the read-only input mount.
	ErrReadOnly = errors.New("monty: read-only mount")
	// ErrPathTraversal is returned when a virtual path attempts traversal or uses invalid characters.
	ErrPathTraversal = errors.New("monty: path traversal rejected")
	// ErrSizeLimit is returned when a write would exceed per-file or total byte limits.
	ErrSizeLimit = errors.New("monty: virtual fs size limit exceeded")
	// ErrIsDir is returned when a file operation targets a directory.
	ErrIsDir = errors.New("monty: path is a directory")
	// ErrNotDir is returned when a directory operation targets a non-directory.
	ErrNotDir = errors.New("monty: path is not a directory")
)

type mountKind int

const (
	mountNone mountKind = iota
	mountInput
	mountOutput
)

// VirtualFSOptions configures a VirtualFS host adapter.
type VirtualFSOptions struct {
	// InputMount is the read-only virtual path prefix. Defaults to "/in".
	InputMount string
	// OutputMount is the writable virtual path prefix. Defaults to "/out".
	OutputMount string
	// Inputs seeds the read-only input mount. Keys may be full virtual paths
	// under InputMount or paths relative to InputMount.
	Inputs map[string][]byte
	// MaxFileBytes caps the size of any single output file. Zero uses DefaultMaxFileBytes.
	MaxFileBytes int64
	// MaxTotalBytes caps the total size of all output files. Zero uses DefaultMaxTotalBytes.
	MaxTotalBytes int64
	// Fallback handles non-OS calls (such as host external functions).
	// Disallowed OS calls and out-of-mount paths never invoke Fallback.
	Fallback HostFunc
}

// VirtualFS is an in-memory virtual filesystem HostFunc adapter for Monty OS calls.
// It exposes a read-only input mount and a writable output mount, rejects path
// traversal and out-of-mount access, and enforces per-file and total byte caps.
type VirtualFS struct {
	mu            sync.RWMutex
	inputMount    string
	outputMount   string
	maxFileBytes  int64
	maxTotalBytes int64
	fallback      HostFunc

	inputs     map[string][]byte
	outputs    map[string][]byte
	outputDirs map[string]bool
	totalBytes int64
}

// NewVirtualFS constructs a VirtualFS with normalized mounts and copied input data.
func NewVirtualFS(opts VirtualFSOptions) *VirtualFS {
	inMount := normalizeMount(opts.InputMount, DefaultInputMount)
	outMount := normalizeMount(opts.OutputMount, DefaultOutputMount)
	maxFile := opts.MaxFileBytes
	if maxFile <= 0 {
		maxFile = DefaultMaxFileBytes
	}
	maxTotal := opts.MaxTotalBytes
	if maxTotal <= 0 {
		maxTotal = DefaultMaxTotalBytes
	}

	vfs := &VirtualFS{
		inputMount:    inMount,
		outputMount:   outMount,
		maxFileBytes:  maxFile,
		maxTotalBytes: maxTotal,
		fallback:      opts.Fallback,
		inputs:        make(map[string][]byte, len(opts.Inputs)),
		outputs:       make(map[string][]byte),
		outputDirs:    map[string]bool{outMount: true},
	}

	for rawKey, data := range opts.Inputs {
		key := rawKey
		if !strings.HasPrefix(key, "/") {
			key = path.Join(inMount, key)
		}
		norm, err := normalizeVirtualPath(key)
		if err != nil {
			continue
		}
		if !isWithinMount(norm, inMount) || norm == inMount {
			continue
		}
		vfs.inputs[norm] = cloneBytes(data)
	}

	return vfs
}

// Host returns a HostFunc suitable for RunOptions.Host.
func (v *VirtualFS) Host() HostFunc {
	return v.handle
}

// HandleOSCall decodes a raw protobuf OsCall via describeOS/osCallName and services it.
func (v *VirtualFS) HandleOSCall(ctx context.Context, oc *pb.OsCall) (any, error) {
	call, err := describeOS(oc)
	if err != nil {
		return nil, err
	}
	return v.handle(ctx, call)
}

// AddInput adds or replaces a file on the read-only input mount. Keys may be
// full virtual paths under InputMount or paths relative to InputMount. Safe
// for concurrent use with other VirtualFS operations.
func (v *VirtualFS) AddInput(virtualPath string, data []byte) error {
	key := virtualPath
	if !strings.HasPrefix(key, "/") {
		key = path.Join(v.inputMount, key)
	}
	norm, err := normalizeVirtualPath(key)
	if err != nil {
		return err
	}
	if !isWithinMount(norm, v.inputMount) || norm == v.inputMount {
		return fmt.Errorf("%w: %s is not under input mount %s", ErrPathTraversal, norm, v.inputMount)
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	v.inputs[norm] = cloneBytes(data)
	return nil
}

// Outputs returns a snapshot copy of all files written under the output mount.
func (v *VirtualFS) Outputs() map[string][]byte {
	v.mu.RLock()
	defer v.mu.RUnlock()

	out := make(map[string][]byte, len(v.outputs))
	for k, data := range v.outputs {
		out[k] = cloneBytes(data)
	}
	return out
}

// OutputBytes returns the total number of bytes currently stored under the output mount.
func (v *VirtualFS) OutputBytes() int64 {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.totalBytes
}

func (v *VirtualFS) handle(ctx context.Context, call *Call) (any, error) {
	switch call.Name {
	// Read / query operations.
	case "exists":
		return v.exists(call)
	case "is_file":
		return v.isFile(call)
	case "is_dir":
		return v.isDir(call)
	case "is_symlink":
		return v.isSymlink(call)
	case "read_text":
		return v.readText(call)
	case "read_bytes":
		return v.readBytes(call)
	case "stat":
		return v.stat(call)
	case "iterdir":
		return v.iterdir(call)
	case "scan":
		return v.scan(call)
	case "resolve", "absolute":
		return v.resolvePath(call)

	// Write / mutate operations.
	case "write_text":
		return v.writeText(call, false)
	case "append_text":
		return v.writeText(call, true)
	case "write_bytes":
		return v.writeBytes(call, false)
	case "append_bytes":
		return v.writeBytes(call, true)
	case "unlink":
		return v.unlink(call)
	case "rmdir":
		return v.rmdir(call)
	case "mkdir":
		return v.mkdir(call)
	case "rename":
		return v.rename(call)

	// Disallowed / unsupported OS calls always answer ErrNotFound.
	// For `import` that raises ModuleNotFoundError in the sandbox.
	case "open",
		"import", "import_stubs",
		"getenv", "get_environ",
		"date_today", "datetime_now",
		"urandom", "time",
		"sleep", "async_sleep", "system_sleep", "async_system_sleep":
		return nil, ErrNotFound

	default:
		if v.fallback != nil {
			return v.fallback(ctx, call)
		}
		return nil, ErrNotFound
	}
}

func (v *VirtualFS) exists(call *Call) (any, error) {
	norm, mount, err := v.resolveCallPath(call)
	if err != nil {
		return nil, err
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.fileExistsLocked(norm, mount) || v.dirExistsLocked(norm, mount), nil
}

func (v *VirtualFS) isFile(call *Call) (any, error) {
	norm, mount, err := v.resolveCallPath(call)
	if err != nil {
		return nil, err
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.fileExistsLocked(norm, mount), nil
}

func (v *VirtualFS) isDir(call *Call) (any, error) {
	norm, mount, err := v.resolveCallPath(call)
	if err != nil {
		return nil, err
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.dirExistsLocked(norm, mount), nil
}

func (v *VirtualFS) isSymlink(call *Call) (any, error) {
	if _, _, err := v.resolveCallPath(call); err != nil {
		return nil, err
	}
	return false, nil
}

func (v *VirtualFS) readText(call *Call) (any, error) {
	data, err := v.readFile(call)
	if err != nil {
		return nil, err
	}
	return string(data), nil
}

func (v *VirtualFS) readBytes(call *Call) (any, error) {
	return v.readFile(call)
}

func (v *VirtualFS) readFile(call *Call) ([]byte, error) {
	norm, mount, err := v.resolveCallPath(call)
	if err != nil {
		return nil, err
	}
	v.mu.RLock()
	defer v.mu.RUnlock()

	if data, ok := v.filesForLocked(mount)[norm]; ok {
		return cloneBytes(data), nil
	}
	if v.dirExistsLocked(norm, mount) {
		return nil, fmt.Errorf("%w: %s", ErrIsDir, norm)
	}
	return nil, ErrNotFound
}

func (v *VirtualFS) stat(call *Call) (any, error) {
	norm, mount, err := v.resolveCallPath(call)
	if err != nil {
		return nil, err
	}
	v.mu.RLock()
	defer v.mu.RUnlock()

	if data, ok := v.filesForLocked(mount)[norm]; ok {
		mode := int64(0o100444)
		if mount == mountOutput {
			mode = 0o100644
		}
		return NewDict(
			[]any{"st_mode", "st_size", "st_mtime", "st_atime", "st_ctime"},
			[]any{mode, int64(len(data)), float64(0), float64(0), float64(0)},
		), nil
	}
	if v.dirExistsLocked(norm, mount) {
		mode := int64(0o040555)
		if mount == mountOutput {
			mode = 0o040755
		}
		return NewDict(
			[]any{"st_mode", "st_size", "st_mtime", "st_atime", "st_ctime"},
			[]any{mode, int64(0), float64(0), float64(0), float64(0)},
		), nil
	}
	return nil, ErrNotFound
}

// scan answers the bounded subtree listing behind os.scandir, os.walk,
// Path.walk and Path.glob. Entries are (path, is_dir, is_file, is_symlink)
// tuples relative to the scan root, with the root itself as "". The virtual
// FS has no symlinks, and Pattern is only a pruning hint the sandbox re-applies
// itself, so the tree within MaxDepth is returned in full.
func (v *VirtualFS) scan(call *Call) (any, error) {
	if len(call.Args) < 1 {
		return nil, fmt.Errorf("%w: scan requires path", ErrProtocol)
	}
	args, ok := call.Args[0].(ScanArgs)
	if !ok {
		return nil, fmt.Errorf("%w: scan argument must be ScanArgs", ErrProtocol)
	}
	norm, mount, err := v.resolveStringPath(args.Path)
	if err != nil {
		return nil, err
	}

	v.mu.RLock()
	defer v.mu.RUnlock()

	rootIsFile := v.fileExistsLocked(norm, mount)
	if !rootIsFile && !v.dirExistsLocked(norm, mount) {
		return nil, ErrNotFound
	}
	entries := []any{Tuple{"", !rootIsFile, rootIsFile, false}}
	if rootIsFile {
		return entries, nil
	}

	prefix := norm + "/"
	dirs := make(map[string]struct{})
	files := make(map[string]struct{})
	addAncestors := func(p string) {
		for d := path.Dir(p); len(d) > len(norm); d = path.Dir(d) {
			dirs[d] = struct{}{}
		}
	}
	for p := range v.filesForLocked(mount) {
		if rest, ok := strings.CutPrefix(p, prefix); ok && rest != "" {
			files[p] = struct{}{}
			addAncestors(p)
		}
	}
	if mount == mountOutput {
		for p := range v.outputDirs {
			if rest, ok := strings.CutPrefix(p, prefix); ok && rest != "" {
				dirs[p] = struct{}{}
				addAncestors(p)
			}
		}
	}

	paths := make([]string, 0, len(dirs)+len(files))
	for p := range dirs {
		paths = append(paths, p)
	}
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	for _, p := range paths {
		rel := strings.TrimPrefix(p, prefix)
		depth := uint32(strings.Count(rel, "/") + 1)
		if args.MaxDepth != nil && depth > *args.MaxDepth {
			continue
		}
		_, isDir := dirs[p]
		_, isFile := files[p]
		entries = append(entries, Tuple{rel, isDir, isFile, false})
	}
	return entries, nil
}

func (v *VirtualFS) iterdir(call *Call) (any, error) {
	norm, mount, err := v.resolveCallPath(call)
	if err != nil {
		return nil, err
	}
	v.mu.RLock()
	defer v.mu.RUnlock()

	if v.fileExistsLocked(norm, mount) {
		return nil, fmt.Errorf("%w: %s", ErrNotDir, norm)
	}
	if !v.dirExistsLocked(norm, mount) {
		return nil, ErrNotFound
	}

	prefix := norm + "/"
	seen := make(map[string]struct{})
	for filePath := range v.filesForLocked(mount) {
		if rest, ok := strings.CutPrefix(filePath, prefix); ok && rest != "" {
			name, _, _ := strings.Cut(rest, "/")
			seen[prefix+name] = struct{}{}
		}
	}
	if mount == mountOutput {
		for dirPath := range v.outputDirs {
			if rest, ok := strings.CutPrefix(dirPath, prefix); ok && rest != "" {
				name, _, _ := strings.Cut(rest, "/")
				seen[prefix+name] = struct{}{}
			}
		}
	}

	entries := make([]string, 0, len(seen))
	for entry := range seen {
		entries = append(entries, entry)
	}
	sort.Strings(entries)

	out := make([]any, len(entries))
	for i, entry := range entries {
		out[i] = entry
	}
	return out, nil
}

func (v *VirtualFS) resolvePath(call *Call) (any, error) {
	norm, _, err := v.resolveCallPath(call)
	if err != nil {
		return nil, err
	}
	return norm, nil
}

func (v *VirtualFS) writeText(call *Call, appendMode bool) (any, error) {
	if len(call.Args) < 2 {
		return nil, fmt.Errorf("%w: %s requires path and data", ErrProtocol, call.Name)
	}
	data, ok := call.Args[1].(string)
	if !ok {
		return nil, fmt.Errorf("%w: %s data must be string", ErrProtocol, call.Name)
	}
	return v.writeData(call, []byte(data), appendMode)
}

func (v *VirtualFS) writeBytes(call *Call, appendMode bool) (any, error) {
	if len(call.Args) < 2 {
		return nil, fmt.Errorf("%w: %s requires path and data", ErrProtocol, call.Name)
	}
	data, ok := call.Args[1].([]byte)
	if !ok {
		return nil, fmt.Errorf("%w: %s data must be bytes", ErrProtocol, call.Name)
	}
	return v.writeData(call, data, appendMode)
}

func (v *VirtualFS) writeData(call *Call, data []byte, appendMode bool) (any, error) {
	norm, mount, err := v.resolveCallPath(call)
	if err != nil {
		return nil, err
	}
	if mount == mountInput {
		return nil, fmt.Errorf("%w: cannot write to %s", ErrReadOnly, norm)
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	if v.dirExistsLocked(norm, mount) {
		return nil, fmt.Errorf("%w: %s", ErrIsDir, norm)
	}

	existing := v.outputs[norm]
	oldSize := int64(len(existing))
	var next []byte
	if appendMode {
		next = make([]byte, len(existing)+len(data))
		copy(next, existing)
		copy(next[len(existing):], data)
	} else {
		next = cloneBytes(data)
	}

	newSize := int64(len(next))
	if newSize > v.maxFileBytes {
		return nil, fmt.Errorf("%w: file %s (%d bytes) exceeds limit (%d bytes)", ErrSizeLimit, norm, newSize, v.maxFileBytes)
	}
	newTotal := v.totalBytes - oldSize + newSize
	if newTotal > v.maxTotalBytes {
		return nil, fmt.Errorf("%w: total output (%d bytes) exceeds limit (%d bytes)", ErrSizeLimit, newTotal, v.maxTotalBytes)
	}

	v.outputs[norm] = next
	v.totalBytes = newTotal
	return int64(len(data)), nil
}

func (v *VirtualFS) unlink(call *Call) (any, error) {
	norm, mount, err := v.resolveCallPath(call)
	if err != nil {
		return nil, err
	}
	if mount == mountInput {
		return nil, fmt.Errorf("%w: cannot unlink %s", ErrReadOnly, norm)
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	existing, ok := v.outputs[norm]
	if !ok {
		if v.dirExistsLocked(norm, mount) {
			return nil, fmt.Errorf("%w: %s", ErrIsDir, norm)
		}
		return nil, ErrNotFound
	}
	v.totalBytes -= int64(len(existing))
	delete(v.outputs, norm)
	return nil, nil
}

func (v *VirtualFS) mkdir(call *Call) (any, error) {
	norm, mount, err := v.resolveCallPath(call)
	if err != nil {
		return nil, err
	}
	if mount == mountInput {
		return nil, fmt.Errorf("%w: cannot mkdir %s", ErrReadOnly, norm)
	}

	parents := false
	existOK := false
	if len(call.Args) >= 2 {
		if b, ok := call.Args[1].(bool); ok {
			parents = b
		}
	}
	if len(call.Args) >= 3 {
		if b, ok := call.Args[2].(bool); ok {
			existOK = b
		}
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	if v.fileExistsLocked(norm, mount) {
		return nil, fmt.Errorf("%w: %s", ErrNotDir, norm)
	}
	if v.dirExistsLocked(norm, mount) {
		if existOK {
			return nil, nil
		}
		return nil, fmt.Errorf("monty: directory already exists: %s", norm)
	}
	parent := path.Dir(norm)
	if !parents && !v.dirExistsLocked(parent, mount) {
		return nil, ErrNotFound
	}
	v.outputDirs[norm] = true
	return nil, nil
}

func (v *VirtualFS) rmdir(call *Call) (any, error) {
	norm, mount, err := v.resolveCallPath(call)
	if err != nil {
		return nil, err
	}
	if mount == mountInput {
		return nil, fmt.Errorf("%w: cannot rmdir %s", ErrReadOnly, norm)
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	if norm == v.outputMount {
		return nil, fmt.Errorf("%w: cannot remove mount root %s", ErrReadOnly, norm)
	}
	if v.fileExistsLocked(norm, mount) {
		return nil, fmt.Errorf("%w: %s", ErrNotDir, norm)
	}
	if !v.dirExistsLocked(norm, mount) {
		return nil, ErrNotFound
	}
	prefix := norm + "/"
	for f := range v.outputs {
		if strings.HasPrefix(f, prefix) {
			return nil, fmt.Errorf("monty: directory not empty: %s", norm)
		}
	}
	for d := range v.outputDirs {
		if strings.HasPrefix(d, prefix) {
			return nil, fmt.Errorf("monty: directory not empty: %s", norm)
		}
	}
	delete(v.outputDirs, norm)
	return nil, nil
}

func (v *VirtualFS) rename(call *Call) (any, error) {
	if len(call.Args) < 2 {
		return nil, fmt.Errorf("%w: rename requires src and dst", ErrProtocol)
	}
	rawSrc, ok := call.Args[0].(string)
	if !ok {
		return nil, fmt.Errorf("%w: rename src must be string", ErrProtocol)
	}
	rawDst, ok := call.Args[1].(string)
	if !ok {
		return nil, fmt.Errorf("%w: rename dst must be string", ErrProtocol)
	}
	src, srcMount, err := v.resolveStringPath(rawSrc)
	if err != nil {
		return nil, err
	}
	dst, dstMount, err := v.resolveStringPath(rawDst)
	if err != nil {
		return nil, err
	}
	if srcMount == mountInput || dstMount == mountInput {
		return nil, fmt.Errorf("%w: cannot rename involving read-only mount", ErrReadOnly)
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	data, ok := v.outputs[src]
	if !ok {
		return nil, ErrNotFound
	}
	if v.dirExistsLocked(dst, dstMount) {
		return nil, fmt.Errorf("%w: %s", ErrIsDir, dst)
	}
	if old, exists := v.outputs[dst]; exists {
		v.totalBytes -= int64(len(old))
	}
	v.outputs[dst] = data
	delete(v.outputs, src)
	return dst, nil
}

func (v *VirtualFS) resolveCallPath(call *Call) (string, mountKind, error) {
	if len(call.Args) < 1 {
		return "", mountNone, fmt.Errorf("%w: %s requires path", ErrProtocol, call.Name)
	}
	raw, ok := call.Args[0].(string)
	if !ok {
		return "", mountNone, fmt.Errorf("%w: %s path must be string", ErrProtocol, call.Name)
	}
	return v.resolveStringPath(raw)
}

func (v *VirtualFS) resolveStringPath(raw string) (string, mountKind, error) {
	norm, err := normalizeVirtualPath(raw)
	if err != nil {
		return "", mountNone, err
	}
	switch {
	case isWithinMount(norm, v.inputMount):
		return norm, mountInput, nil
	case isWithinMount(norm, v.outputMount):
		return norm, mountOutput, nil
	default:
		return "", mountNone, ErrNotFound
	}
}

func (v *VirtualFS) filesForLocked(mount mountKind) map[string][]byte {
	if mount == mountInput {
		return v.inputs
	}
	return v.outputs
}

func (v *VirtualFS) fileExistsLocked(norm string, mount mountKind) bool {
	_, ok := v.filesForLocked(mount)[norm]
	return ok
}

func (v *VirtualFS) dirExistsLocked(norm string, mount mountKind) bool {
	if mount == mountInput && norm == v.inputMount {
		return true
	}
	if mount == mountOutput && (norm == v.outputMount || v.outputDirs[norm]) {
		return true
	}
	prefix := norm + "/"
	for filePath := range v.filesForLocked(mount) {
		if strings.HasPrefix(filePath, prefix) {
			return true
		}
	}
	if mount == mountOutput {
		for dirPath := range v.outputDirs {
			if strings.HasPrefix(dirPath, prefix) {
				return true
			}
		}
	}
	return false
}

func normalizeMount(raw, fallback string) string {
	if raw == "" {
		return fallback
	}
	cleaned := path.Clean("/" + strings.TrimPrefix(raw, "/"))
	if cleaned == "/" {
		return fallback
	}
	return cleaned
}

func normalizeVirtualPath(raw string) (string, error) {
	if raw == "" || strings.ContainsRune(raw, '\x00') || strings.ContainsRune(raw, '\\') {
		return "", fmt.Errorf("%w: %q", ErrPathTraversal, raw)
	}
	if !strings.HasPrefix(raw, "/") {
		return "", fmt.Errorf("%w: relative path %q", ErrPathTraversal, raw)
	}
	for _, seg := range strings.Split(raw, "/") {
		if seg == ".." {
			return "", fmt.Errorf("%w: %q", ErrPathTraversal, raw)
		}
	}
	return path.Clean(raw), nil
}

func isWithinMount(norm, mount string) bool {
	return norm == mount || strings.HasPrefix(norm, mount+"/")
}

func cloneBytes(b []byte) []byte {
	if b == nil {
		return []byte{}
	}
	cp := make([]byte, len(b))
	copy(cp, b)
	return cp
}
