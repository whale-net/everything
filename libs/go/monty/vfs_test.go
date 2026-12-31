package monty

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/whale-net/everything/libs/go/monty/protos"
)

func TestVirtualFSReadTextAndBytes(t *testing.T) {
	vfs := NewVirtualFS(VirtualFSOptions{
		Inputs: map[string][]byte{
			"hello.txt":      []byte("hello world"),
			"/in/sub/raw.bi": {0x00, 0x01, 0xfe, 0xff},
		},
	})
	ctx := context.Background()

	txt, err := vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_ReadText{ReadText: "/in/hello.txt"}})
	require.NoError(t, err)
	assert.Equal(t, "hello world", txt)

	raw, err := vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_ReadBytes{ReadBytes: "/in/sub/raw.bi"}})
	require.NoError(t, err)
	assert.Equal(t, []byte{0x00, 0x01, 0xfe, 0xff}, raw)

	// Mutating the returned slice must not affect subsequent reads.
	raw.([]byte)[0] = 0x99
	raw2, err := vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_ReadBytes{ReadBytes: "/in/sub/raw.bi"}})
	require.NoError(t, err)
	assert.Equal(t, byte(0x00), raw2.([]byte)[0])

	// Missing file and directory read errors.
	_, err = vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_ReadText{ReadText: "/in/missing.txt"}})
	assert.ErrorIs(t, err, ErrNotFound)

	_, err = vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_ReadText{ReadText: "/in/sub"}})
	assert.ErrorIs(t, err, ErrIsDir)
}

func TestVirtualFSWriteAndAppend(t *testing.T) {
	vfs := NewVirtualFS(VirtualFSOptions{})
	ctx := context.Background()

	n, err := vfs.HandleOSCall(ctx, &pb.OsCall{
		Call: &pb.OsCall_WriteText{WriteText: &pb.OsCall_TextWrite{Path: "/out/note.txt", Data: "first"}},
	})
	require.NoError(t, err)
	assert.Equal(t, int64(5), n)

	n, err = vfs.HandleOSCall(ctx, &pb.OsCall{
		Call: &pb.OsCall_AppendText{AppendText: &pb.OsCall_TextWrite{Path: "/out/note.txt", Data: "-second"}},
	})
	require.NoError(t, err)
	assert.Equal(t, int64(7), n)

	got, err := vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_ReadText{ReadText: "/out/note.txt"}})
	require.NoError(t, err)
	assert.Equal(t, "first-second", got)

	n, err = vfs.HandleOSCall(ctx, &pb.OsCall{
		Call: &pb.OsCall_WriteBytes{WriteBytes: &pb.OsCall_BytesWrite{Path: "/out/data.bin", Data: []byte{1, 2}}},
	})
	require.NoError(t, err)
	assert.Equal(t, int64(2), n)

	n, err = vfs.HandleOSCall(ctx, &pb.OsCall{
		Call: &pb.OsCall_AppendBytes{AppendBytes: &pb.OsCall_BytesWrite{Path: "/out/data.bin", Data: []byte{3, 4}}},
	})
	require.NoError(t, err)
	assert.Equal(t, int64(2), n)

	gotBytes, err := vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_ReadBytes{ReadBytes: "/out/data.bin"}})
	require.NoError(t, err)
	assert.Equal(t, []byte{1, 2, 3, 4}, gotBytes)

	outputs := vfs.Outputs()
	assert.Equal(t, map[string][]byte{
		"/out/note.txt": []byte("first-second"),
		"/out/data.bin": {1, 2, 3, 4},
	}, outputs)
	assert.Equal(t, int64(16), vfs.OutputBytes())

	// Input mount is strictly read-only.
	_, err = vfs.HandleOSCall(ctx, &pb.OsCall{
		Call: &pb.OsCall_WriteText{WriteText: &pb.OsCall_TextWrite{Path: "/in/nope.txt", Data: "x"}},
	})
	assert.ErrorIs(t, err, ErrReadOnly)

	_, err = vfs.HandleOSCall(ctx, &pb.OsCall{
		Call: &pb.OsCall_WriteBytes{WriteBytes: &pb.OsCall_BytesWrite{Path: "/in/nope.bin", Data: []byte{1}}},
	})
	assert.ErrorIs(t, err, ErrReadOnly)

	// Writing to the mount root directory fails with ErrIsDir.
	_, err = vfs.HandleOSCall(ctx, &pb.OsCall{
		Call: &pb.OsCall_WriteText{WriteText: &pb.OsCall_TextWrite{Path: "/out", Data: "x"}},
	})
	assert.ErrorIs(t, err, ErrIsDir)
}

func TestVirtualFSExistsStatIterdir(t *testing.T) {
	vfs := NewVirtualFS(VirtualFSOptions{
		Inputs: map[string][]byte{
			"/in/b.txt":     []byte("bb"),
			"/in/a.txt":     []byte("a"),
			"/in/dir/c.txt": []byte("ccc"),
			"/in/dir/d.txt": []byte("dddd"),
		},
	})
	ctx := context.Background()

	tests := []struct {
		name string
		call *pb.OsCall
		want any
	}{
		{"root exists", &pb.OsCall{Call: &pb.OsCall_Exists{Exists: "/in"}}, true},
		{"file exists", &pb.OsCall{Call: &pb.OsCall_Exists{Exists: "/in/a.txt"}}, true},
		{"dir exists", &pb.OsCall{Call: &pb.OsCall_Exists{Exists: "/in/dir"}}, true},
		{"missing not exists", &pb.OsCall{Call: &pb.OsCall_Exists{Exists: "/in/nope"}}, false},
		{"is_file true", &pb.OsCall{Call: &pb.OsCall_IsFile{IsFile: "/in/a.txt"}}, true},
		{"is_file false on dir", &pb.OsCall{Call: &pb.OsCall_IsFile{IsFile: "/in/dir"}}, false},
		{"is_dir true on mount", &pb.OsCall{Call: &pb.OsCall_IsDir{IsDir: "/out"}}, true},
		{"is_dir true on nested", &pb.OsCall{Call: &pb.OsCall_IsDir{IsDir: "/in/dir"}}, true},
		{"is_dir false on file", &pb.OsCall{Call: &pb.OsCall_IsDir{IsDir: "/in/a.txt"}}, false},
		{"is_symlink always false", &pb.OsCall{Call: &pb.OsCall_IsSymlink{IsSymlink: "/in/a.txt"}}, false},
		{"resolve cleans dot", &pb.OsCall{Call: &pb.OsCall_Resolve{Resolve: "/in/./a.txt"}}, "/in/a.txt"},
		{"absolute cleans slashes", &pb.OsCall{Call: &pb.OsCall_Absolute{Absolute: "/out//sub/file.txt"}}, "/out/sub/file.txt"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := vfs.HandleOSCall(ctx, tc.call)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	// stat on file returns encodable *Dict with expected size and mode.
	st, err := vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_Stat{Stat: "/in/dir/d.txt"}})
	require.NoError(t, err)
	dict, ok := st.(*Dict)
	require.True(t, ok)
	statMap := dictToMap(t, dict)
	assert.Equal(t, int64(4), statMap["st_size"])
	assert.Equal(t, int64(0o100444), statMap["st_mode"])

	// Verify stat result encodes through EncodeArena without error.
	_, _, err = EncodeArena([]any{st})
	require.NoError(t, err)

	// stat on directory.
	dirStat, err := vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_Stat{Stat: "/in/dir"}})
	require.NoError(t, err)
	dirMap := dictToMap(t, dirStat.(*Dict))
	assert.Equal(t, int64(0), dirMap["st_size"])
	assert.Equal(t, int64(0o040555), dirMap["st_mode"])

	// stat on missing file.
	_, err = vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_Stat{Stat: "/in/missing"}})
	assert.ErrorIs(t, err, ErrNotFound)

	// iterdir returns sorted immediate children.
	entries, err := vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_Iterdir{Iterdir: "/in"}})
	require.NoError(t, err)
	assert.Equal(t, []any{"/in/a.txt", "/in/b.txt", "/in/dir"}, entries)

	subEntries, err := vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_Iterdir{Iterdir: "/in/dir"}})
	require.NoError(t, err)
	assert.Equal(t, []any{"/in/dir/c.txt", "/in/dir/d.txt"}, subEntries)

	_, err = vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_Iterdir{Iterdir: "/in/a.txt"}})
	assert.ErrorIs(t, err, ErrNotDir)

	_, err = vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_Iterdir{Iterdir: "/in/missing"}})
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestVirtualFSMkdirRmdirUnlinkRename(t *testing.T) {
	vfs := NewVirtualFS(VirtualFSOptions{
		Inputs: map[string][]byte{"/in/src.txt": []byte("immutable")},
	})
	ctx := context.Background()

	_, err := vfs.HandleOSCall(ctx, &pb.OsCall{
		Call: &pb.OsCall_Mkdir_{Mkdir: &pb.OsCall_Mkdir{Path: "/out/sub", Parents: false, ExistOk: false}},
	})
	require.NoError(t, err)

	// Duplicate mkdir without exist_ok fails.
	_, err = vfs.HandleOSCall(ctx, &pb.OsCall{
		Call: &pb.OsCall_Mkdir_{Mkdir: &pb.OsCall_Mkdir{Path: "/out/sub", Parents: false, ExistOk: false}},
	})
	require.Error(t, err)

	// Duplicate mkdir with exist_ok succeeds.
	_, err = vfs.HandleOSCall(ctx, &pb.OsCall{
		Call: &pb.OsCall_Mkdir_{Mkdir: &pb.OsCall_Mkdir{Path: "/out/sub", Parents: false, ExistOk: true}},
	})
	require.NoError(t, err)

	_, err = vfs.HandleOSCall(ctx, &pb.OsCall{
		Call: &pb.OsCall_WriteText{WriteText: &pb.OsCall_TextWrite{Path: "/out/sub/a.txt", Data: "data"}},
	})
	require.NoError(t, err)

	// rmdir on non-empty dir fails.
	_, err = vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_Rmdir{Rmdir: "/out/sub"}})
	require.Error(t, err)

	// rename within /out succeeds.
	dst, err := vfs.HandleOSCall(ctx, &pb.OsCall{
		Call: &pb.OsCall_Rename_{Rename: &pb.OsCall_Rename{Src: "/out/sub/a.txt", Dst: "/out/b.txt"}},
	})
	require.NoError(t, err)
	assert.Equal(t, "/out/b.txt", dst)
	assert.Equal(t, int64(4), vfs.OutputBytes())

	// rename from /in is rejected as read-only.
	_, err = vfs.HandleOSCall(ctx, &pb.OsCall{
		Call: &pb.OsCall_Rename_{Rename: &pb.OsCall_Rename{Src: "/in/src.txt", Dst: "/out/stolen.txt"}},
	})
	assert.ErrorIs(t, err, ErrReadOnly)

	// rmdir now succeeds once empty.
	_, err = vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_Rmdir{Rmdir: "/out/sub"}})
	require.NoError(t, err)

	// unlink removes file and frees byte accounting.
	_, err = vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_Unlink{Unlink: "/out/b.txt"}})
	require.NoError(t, err)
	assert.Equal(t, int64(0), vfs.OutputBytes())
	assert.Empty(t, vfs.Outputs())
}

func TestVirtualFSPathTraversalAndMountConfinement(t *testing.T) {
	vfs := NewVirtualFS(VirtualFSOptions{
		Inputs: map[string][]byte{"/in/ok.txt": []byte("ok")},
	})
	ctx := context.Background()

	traversalPaths := []string{
		"/in/../etc/passwd",
		"/in/../out/secret",
		"/out/../../etc/shadow",
		"/in/sub/../ok.txt",
		"relative/path.txt",
		"../escape.txt",
		"",
		"/in/bad\x00name.txt",
		`/in\escape.txt`,
	}
	for _, p := range traversalPaths {
		t.Run("traversal_"+p, func(t *testing.T) {
			_, err := vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_ReadText{ReadText: p}})
			assert.ErrorIs(t, err, ErrPathTraversal)
		})
	}

	outsidePaths := []string{
		"/etc/passwd",
		"/tmp/file.txt",
		"/",
		"/input/ok.txt",
		"/output/file.txt",
	}
	for _, p := range outsidePaths {
		t.Run("outside_"+p, func(t *testing.T) {
			_, err := vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_Exists{Exists: p}})
			assert.ErrorIs(t, err, ErrNotFound)
		})
	}
}

func TestVirtualFSByteCaps(t *testing.T) {
	vfs := NewVirtualFS(VirtualFSOptions{
		MaxFileBytes:  8,
		MaxTotalBytes: 12,
	})
	ctx := context.Background()

	// Exceeds per-file cap (9 > 8).
	_, err := vfs.HandleOSCall(ctx, &pb.OsCall{
		Call: &pb.OsCall_WriteBytes{WriteBytes: &pb.OsCall_BytesWrite{Path: "/out/big.bin", Data: make([]byte, 9)}},
	})
	assert.ErrorIs(t, err, ErrSizeLimit)
	assert.Equal(t, int64(0), vfs.OutputBytes())

	// Write 7 bytes (ok).
	_, err = vfs.HandleOSCall(ctx, &pb.OsCall{
		Call: &pb.OsCall_WriteText{WriteText: &pb.OsCall_TextWrite{Path: "/out/a.txt", Data: "1234567"}},
	})
	require.NoError(t, err)
	assert.Equal(t, int64(7), vfs.OutputBytes())

	// Second file of 6 bytes exceeds total cap (7 + 6 = 13 > 12).
	_, err = vfs.HandleOSCall(ctx, &pb.OsCall{
		Call: &pb.OsCall_WriteText{WriteText: &pb.OsCall_TextWrite{Path: "/out/b.txt", Data: "abcdef"}},
	})
	assert.ErrorIs(t, err, ErrSizeLimit)
	assert.Equal(t, int64(7), vfs.OutputBytes())

	// Append 2 bytes to /out/a.txt exceeds per-file cap (7 + 2 = 9 > 8) and does not mutate.
	_, err = vfs.HandleOSCall(ctx, &pb.OsCall{
		Call: &pb.OsCall_AppendText{AppendText: &pb.OsCall_TextWrite{Path: "/out/a.txt", Data: "89"}},
	})
	assert.ErrorIs(t, err, ErrSizeLimit)
	got, err := vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_ReadText{ReadText: "/out/a.txt"}})
	require.NoError(t, err)
	assert.Equal(t, "1234567", got)

	// Overwriting /out/a.txt reclaims its 7 bytes before checking total (8 <= 12).
	_, err = vfs.HandleOSCall(ctx, &pb.OsCall{
		Call: &pb.OsCall_WriteText{WriteText: &pb.OsCall_TextWrite{Path: "/out/a.txt", Data: "12345678"}},
	})
	require.NoError(t, err)
	assert.Equal(t, int64(8), vfs.OutputBytes())

	// Second file of 4 bytes fits exactly at total cap (8 + 4 = 12).
	_, err = vfs.HandleOSCall(ctx, &pb.OsCall{
		Call: &pb.OsCall_WriteText{WriteText: &pb.OsCall_TextWrite{Path: "/out/b.txt", Data: "wxyz"}},
	})
	require.NoError(t, err)
	assert.Equal(t, int64(12), vfs.OutputBytes())
}

func TestVirtualFSDisallowedOSCallsReturnNotFound(t *testing.T) {
	fallbackCalled := false
	vfs := NewVirtualFS(VirtualFSOptions{
		Fallback: func(_ context.Context, call *Call) (any, error) {
			fallbackCalled = true
			return "from-fallback:" + call.Name, nil
		},
	})
	ctx := context.Background()

	arena, roots := mustArena(t, nil)
	disallowed := []*pb.OsCall{
		{Call: &pb.OsCall_Getenv_{Getenv: &pb.OsCall_Getenv{Key: "SECRET", Default: roots[0]}}, Values: arena},
		{Call: &pb.OsCall_GetEnviron{GetEnviron: &pb.Unit{}}},
		{Call: &pb.OsCall_DateToday{DateToday: &pb.Unit{}}},
		{Call: &pb.OsCall_DateTimeNow_{DateTimeNow: &pb.OsCall_DateTimeNow{}}},
		{Call: &pb.OsCall_Urandom_{Urandom: &pb.OsCall_Urandom{Size: 16}}},
		{Call: &pb.OsCall_Time{Time: &pb.OsCall_TimeCall{Caller: "time.time"}}},
		{Call: &pb.OsCall_Sleep_{Sleep: &pb.OsCall_Sleep{Seconds: 1}}},
		{Call: &pb.OsCall_AsyncSleep_{AsyncSleep: &pb.OsCall_AsyncSleep{Delay: 1}}},
		{Call: &pb.OsCall_SystemSleep{SystemSleep: &pb.OsCall_Sleep{Seconds: 1}}},
		{Call: &pb.OsCall_AsyncSystemSleep{AsyncSystemSleep: &pb.OsCall_AsyncSleep{Delay: 1}}},
		{Call: &pb.OsCall_Open_{Open: &pb.OsCall_Open{Path: "/in/a.txt", Mode: "r"}}},
		{Call: &pb.OsCall_Import_{Import: &pb.OsCall_Import{Module: "struct"}}},
		{Call: &pb.OsCall_ImportStubs_{ImportStubs: &pb.OsCall_ImportStubs{Modules: []string{"struct"}}}},
		{Call: &pb.OsCall_Exists{Exists: "/etc/passwd"}},
	}
	for _, oc := range disallowed {
		_, err := vfs.HandleOSCall(ctx, oc)
		assert.ErrorIs(t, err, ErrNotFound)
		assert.False(t, fallbackCalled, "disallowed OS call must not invoke fallback")
	}

	// Non-OS external function calls delegate to Fallback.
	res, err := vfs.Host()(ctx, &Call{Name: "custom_tool"})
	require.NoError(t, err)
	assert.Equal(t, "from-fallback:custom_tool", res)
	assert.True(t, fallbackCalled)
}

func TestVirtualFSScan(t *testing.T) {
	vfs := NewVirtualFS(VirtualFSOptions{
		Inputs: map[string][]byte{
			"data.txt":       []byte("a"),
			"sub/nested.txt": []byte("b"),
		},
	})
	ctx := context.Background()

	scan := func(args ScanArgs) (any, error) {
		return vfs.Host()(ctx, &Call{Name: "scan", Args: []any{args}})
	}

	got, err := scan(ScanArgs{Path: "/in"})
	require.NoError(t, err)
	assert.Equal(t, []any{
		Tuple{"", true, false, false},
		Tuple{"data.txt", false, true, false},
		Tuple{"sub", true, false, false},
		Tuple{"sub/nested.txt", false, true, false},
	}, got)

	depthOne := uint32(1)
	got, err = scan(ScanArgs{Path: "/in", MaxDepth: &depthOne})
	require.NoError(t, err)
	assert.Equal(t, []any{
		Tuple{"", true, false, false},
		Tuple{"data.txt", false, true, false},
		Tuple{"sub", true, false, false},
	}, got, "max_depth 1 returns the root and its children")

	zero := uint32(0)
	got, err = scan(ScanArgs{Path: "/in/sub", MaxDepth: &zero})
	require.NoError(t, err)
	assert.Equal(t, []any{Tuple{"", true, false, false}}, got)

	// A file root is reported as the root entry alone.
	got, err = scan(ScanArgs{Path: "/in/data.txt"})
	require.NoError(t, err)
	assert.Equal(t, []any{Tuple{"", false, true, false}}, got)

	_, err = scan(ScanArgs{Path: "/in/missing"})
	assert.ErrorIs(t, err, ErrNotFound)

	// Outputs written during the run appear in a later scan.
	_, err = vfs.Host()(ctx, &Call{Name: "write_text", Args: []any{"/out/result.txt", "ok"}})
	require.NoError(t, err)
	got, err = scan(ScanArgs{Path: "/out"})
	require.NoError(t, err)
	assert.Equal(t, []any{
		Tuple{"", true, false, false},
		Tuple{"result.txt", false, true, false},
	}, got)
}

func TestVirtualFSWithSessionRun(t *testing.T) {
	vfs := NewVirtualFS(VirtualFSOptions{
		Inputs: map[string][]byte{"/in/msg.txt": []byte("hello")},
	})

	complete, cRoots := mustArena(t, int64(11))
	conn := newFakeConn(
		evtOsCall(&pb.OsCall{Call: &pb.OsCall_ReadText{ReadText: "/in/msg.txt"}}),
		evtOsCall(&pb.OsCall{Call: &pb.OsCall_WriteText{WriteText: &pb.OsCall_TextWrite{Path: "/out/reply.txt", Data: "hello world"}}}),
		evtComplete(cRoots[0], complete),
	)
	s := newTestSession(conn, Limits{})

	res, err := s.Run(context.Background(), "write reply", RunOptions{Host: vfs.Host()})
	require.NoError(t, err)
	assert.Equal(t, int64(11), res.Value)
	assert.Equal(t, map[string][]byte{"/out/reply.txt": []byte("hello world")}, vfs.Outputs())
}

func TestVirtualFSEdgeCases(t *testing.T) {
	ctx := context.Background()

	t.Run("custom mounts and ignored unsafe inputs", func(t *testing.T) {
		vfs := NewVirtualFS(VirtualFSOptions{
			InputMount:  "data/in/",
			OutputMount: "/data/out/",
			Inputs: map[string][]byte{
				"ok.txt":             []byte("ok"),
				"../escape.txt":      []byte("bad"),
				"/other/outside.txt": []byte("bad"),
			},
		})
		got, err := vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_ReadText{ReadText: "/data/in/ok.txt"}})
		require.NoError(t, err)
		assert.Equal(t, "ok", got)

		entries, err := vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_Iterdir{Iterdir: "/data/in"}})
		require.NoError(t, err)
		assert.Equal(t, []any{"/data/in/ok.txt"}, entries)

		_, err = vfs.HandleOSCall(ctx, &pb.OsCall{
			Call: &pb.OsCall_WriteText{WriteText: &pb.OsCall_TextWrite{Path: "/data/out/res.txt", Data: "done"}},
		})
		require.NoError(t, err)

		// Mutating snapshot returned by Outputs must not affect internal state.
		snap := vfs.Outputs()
		snap["/data/out/res.txt"][0] = 'X'
		snap["/data/out/injected.txt"] = []byte("nope")
		assert.Equal(t, map[string][]byte{"/data/out/res.txt": []byte("done")}, vfs.Outputs())
	})

	t.Run("mkdir rmdir unlink rename errors and accounting", func(t *testing.T) {
		vfs := NewVirtualFS(VirtualFSOptions{
			Inputs: map[string][]byte{"/in/ro.txt": []byte("ro")},
		})

		// mkdir without parents fails when parent does not exist.
		_, err := vfs.HandleOSCall(ctx, &pb.OsCall{
			Call: &pb.OsCall_Mkdir_{Mkdir: &pb.OsCall_Mkdir{Path: "/out/a/b", Parents: false}},
		})
		assert.ErrorIs(t, err, ErrNotFound)

		// mkdir with parents succeeds.
		_, err = vfs.HandleOSCall(ctx, &pb.OsCall{
			Call: &pb.OsCall_Mkdir_{Mkdir: &pb.OsCall_Mkdir{Path: "/out/a/b", Parents: true}},
		})
		require.NoError(t, err)

		// mkdir on read-only mount fails.
		_, err = vfs.HandleOSCall(ctx, &pb.OsCall{
			Call: &pb.OsCall_Mkdir_{Mkdir: &pb.OsCall_Mkdir{Path: "/in/dir"}},
		})
		assert.ErrorIs(t, err, ErrReadOnly)

		// rmdir errors.
		_, err = vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_Rmdir{Rmdir: "/out"}})
		assert.ErrorIs(t, err, ErrReadOnly)
		_, err = vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_Rmdir{Rmdir: "/in/dir"}})
		assert.ErrorIs(t, err, ErrReadOnly)
		_, err = vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_Rmdir{Rmdir: "/out/missing"}})
		assert.ErrorIs(t, err, ErrNotFound)

		// Write two files and rename one over the other to verify byte accounting.
		_, err = vfs.HandleOSCall(ctx, &pb.OsCall{
			Call: &pb.OsCall_WriteText{WriteText: &pb.OsCall_TextWrite{Path: "/out/a/b/file.txt", Data: "12345"}},
		})
		require.NoError(t, err)
		_, err = vfs.HandleOSCall(ctx, &pb.OsCall{
			Call: &pb.OsCall_WriteText{WriteText: &pb.OsCall_TextWrite{Path: "/out/dst.txt", Data: "123"}},
		})
		require.NoError(t, err)
		assert.Equal(t, int64(8), vfs.OutputBytes())

		// mkdir on existing file fails with ErrNotDir.
		_, err = vfs.HandleOSCall(ctx, &pb.OsCall{
			Call: &pb.OsCall_Mkdir_{Mkdir: &pb.OsCall_Mkdir{Path: "/out/dst.txt"}},
		})
		assert.ErrorIs(t, err, ErrNotDir)

		// rmdir on existing file fails with ErrNotDir.
		_, err = vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_Rmdir{Rmdir: "/out/dst.txt"}})
		assert.ErrorIs(t, err, ErrNotDir)

		// stat on output file and dir reflects writable mode bits.
		fileStat, err := vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_Stat{Stat: "/out/dst.txt"}})
		require.NoError(t, err)
		assert.Equal(t, int64(0o100644), dictToMap(t, fileStat.(*Dict))["st_mode"])
		dirStat, err := vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_Stat{Stat: "/out/a"}})
		require.NoError(t, err)
		assert.Equal(t, int64(0o040755), dictToMap(t, dirStat.(*Dict))["st_mode"])

		// iterdir on /out returns sorted immediate children without duplicates.
		entries, err := vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_Iterdir{Iterdir: "/out"}})
		require.NoError(t, err)
		assert.Equal(t, []any{"/out/a", "/out/dst.txt"}, entries)

		// rename over existing file frees overwritten bytes.
		_, err = vfs.HandleOSCall(ctx, &pb.OsCall{
			Call: &pb.OsCall_Rename_{Rename: &pb.OsCall_Rename{Src: "/out/a/b/file.txt", Dst: "/out/dst.txt"}},
		})
		require.NoError(t, err)
		assert.Equal(t, int64(5), vfs.OutputBytes())

		// rename error cases.
		_, err = vfs.HandleOSCall(ctx, &pb.OsCall{
			Call: &pb.OsCall_Rename_{Rename: &pb.OsCall_Rename{Src: "/out/missing.txt", Dst: "/out/x.txt"}},
		})
		assert.ErrorIs(t, err, ErrNotFound)
		_, err = vfs.HandleOSCall(ctx, &pb.OsCall{
			Call: &pb.OsCall_Rename_{Rename: &pb.OsCall_Rename{Src: "/out/dst.txt", Dst: "/out/a"}},
		})
		assert.ErrorIs(t, err, ErrIsDir)
		_, err = vfs.HandleOSCall(ctx, &pb.OsCall{
			Call: &pb.OsCall_Rename_{Rename: &pb.OsCall_Rename{Src: "/out/dst.txt", Dst: "/in/dst.txt"}},
		})
		assert.ErrorIs(t, err, ErrReadOnly)

		// unlink error cases.
		_, err = vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_Unlink{Unlink: "/in/ro.txt"}})
		assert.ErrorIs(t, err, ErrReadOnly)
		_, err = vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_Unlink{Unlink: "/out/a"}})
		assert.ErrorIs(t, err, ErrIsDir)
		_, err = vfs.HandleOSCall(ctx, &pb.OsCall{Call: &pb.OsCall_Unlink{Unlink: "/out/missing.txt"}})
		assert.ErrorIs(t, err, ErrNotFound)
	})
}

func TestVirtualFSAddInput(t *testing.T) {
	ctx := context.Background()
	vfs := NewVirtualFS(VirtualFSOptions{
		Inputs: map[string][]byte{"/in/seed.txt": []byte("seed")},
	})

	require.NoError(t, vfs.AddInput("/in/subcalls/1.json", []byte(`{"x":1}`)))
	require.NoError(t, vfs.AddInput("subcalls/2.txt", []byte("two")))

	got, err := vfs.Host()(ctx, &Call{Name: "read_text", Args: []any{"/in/subcalls/1.json"}})
	require.NoError(t, err)
	assert.Equal(t, `{"x":1}`, got)

	got, err = vfs.Host()(ctx, &Call{Name: "read_text", Args: []any{"/in/subcalls/2.txt"}})
	require.NoError(t, err)
	assert.Equal(t, "two", got)

	// Replacing an existing input overwrites its contents.
	require.NoError(t, vfs.AddInput("/in/seed.txt", []byte("replaced")))
	got, err = vfs.Host()(ctx, &Call{Name: "read_text", Args: []any{"/in/seed.txt"}})
	require.NoError(t, err)
	assert.Equal(t, "replaced", got)

	// AddInput copies its data and reads return copies.
	src := []byte("original")
	require.NoError(t, vfs.AddInput("/in/clone.txt", src))
	src[0] = 'X'
	raw, err := vfs.Host()(ctx, &Call{Name: "read_bytes", Args: []any{"/in/clone.txt"}})
	require.NoError(t, err)
	assert.Equal(t, []byte("original"), raw)
	raw.([]byte)[0] = 'Y'
	raw2, err := vfs.Host()(ctx, &Call{Name: "read_bytes", Args: []any{"/in/clone.txt"}})
	require.NoError(t, err)
	assert.Equal(t, []byte("original"), raw2)

	// Added inputs are visible to iterdir and remain read-only.
	entries, err := vfs.Host()(ctx, &Call{Name: "iterdir", Args: []any{"/in/subcalls"}})
	require.NoError(t, err)
	assert.Equal(t, []any{"/in/subcalls/1.json", "/in/subcalls/2.txt"}, entries)

	_, err = vfs.Host()(ctx, &Call{Name: "write_text", Args: []any{"/in/subcalls/1.json", "tamper"}})
	assert.ErrorIs(t, err, ErrReadOnly)

	badPaths := []string{
		"",
		"/in",
		"/out/file.txt",
		"/in/../etc/passwd",
		`/in\bad.txt`,
		"/in/bad\x00name",
	}
	for _, p := range badPaths {
		err := vfs.AddInput(p, []byte("x"))
		require.Error(t, err, "path %q must be rejected", p)
		assert.ErrorIs(t, err, ErrPathTraversal)
	}
}

func TestVirtualFSAddInputCustomMount(t *testing.T) {
	vfs := NewVirtualFS(VirtualFSOptions{InputMount: "data/in/"})
	ctx := context.Background()

	require.NoError(t, vfs.AddInput("sub/file.txt", []byte("custom")))
	got, err := vfs.Host()(ctx, &Call{Name: "read_text", Args: []any{"/data/in/sub/file.txt"}})
	require.NoError(t, err)
	assert.Equal(t, "custom", got)

	err = vfs.AddInput("/in/sub/file.txt", []byte("wrong-mount"))
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrPathTraversal)
}

func TestVirtualFSAddInputConcurrent(t *testing.T) {
	ctx := context.Background()
	vfs := NewVirtualFS(VirtualFSOptions{
		Inputs: map[string][]byte{"/in/preloaded.txt": []byte("preloaded")},
	})

	const workers = 32
	var wg sync.WaitGroup
	errCh := make(chan error, workers*2)

	for i := 0; i < workers; i++ {
		i := i
		wg.Add(2)
		go func() {
			defer wg.Done()
			path := fmt.Sprintf("/in/subcalls/%d.txt", i)
			if err := vfs.AddInput(path, []byte(fmt.Sprintf("payload-%d", i))); err != nil {
				errCh <- err
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				got, err := vfs.Host()(ctx, &Call{Name: "read_text", Args: []any{"/in/preloaded.txt"}})
				if err != nil {
					errCh <- err
					return
				}
				if got != "preloaded" {
					errCh <- fmt.Errorf("read got %v", got)
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		require.NoError(t, err)
	}

	for i := 0; i < workers; i++ {
		path := fmt.Sprintf("/in/subcalls/%d.txt", i)
		got, err := vfs.Host()(ctx, &Call{Name: "read_text", Args: []any{path}})
		require.NoError(t, err)
		assert.Equal(t, fmt.Sprintf("payload-%d", i), got)
	}
}

func dictToMap(t *testing.T, d *Dict) map[string]any {
	t.Helper()
	out := make(map[string]any, len(d.Keys))
	for i, k := range d.Keys {
		ks, ok := k.(string)
		require.True(t, ok)
		out[ks] = d.Values[i]
	}
	return out
}
