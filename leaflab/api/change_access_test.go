package main

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

// The calls a token makes to change a board all count as writes.
func TestChangeAccess_TokenWriteCallsAreWrites(t *testing.T) {
	for _, name := range []string{"PushDeviceConfig", "QueueDevOffer", "RequestDevUpload"} {
		method := "/leaflab.api.v1.LeafLabAPI/" + name
		if !apiTokenMethods[method] || !isWriteMethod(method) {
			t.Errorf("%s: want a token-callable write, got token=%v write=%v", name, apiTokenMethods[method], isWriteMethod(method))
		}
	}
}

// Change access is granted only in the web UI: no RPC is named for it or
// accepts it anywhere in its request.
func TestChangeAccess_NoRPCCanGrantIt(t *testing.T) {
	mentions := func(name protoreflect.Name) bool {
		return strings.Contains(strings.ReplaceAll(strings.ToLower(string(name)), "_", ""), "changeaccess")
	}
	seen := map[protoreflect.FullName]bool{}
	var check func(protoreflect.MessageDescriptor)
	check = func(m protoreflect.MessageDescriptor) {
		if seen[m.FullName()] {
			return
		}
		seen[m.FullName()] = true
		for i := 0; i < m.Fields().Len(); i++ {
			f := m.Fields().Get(i)
			if mentions(f.Name()) {
				t.Errorf("request field %s carries change access", f.FullName())
			}
			if f.Message() != nil {
				check(f.Message())
			}
		}
	}
	services := (&leaflabapipb.ListBoardsRequest{}).ProtoReflect().Descriptor().ParentFile().Services()
	methods := 0
	for i := 0; i < services.Len(); i++ {
		for j := 0; j < services.Get(i).Methods().Len(); j++ {
			m := services.Get(i).Methods().Get(j)
			methods++
			if mentions(m.Name()) {
				t.Errorf("RPC %s grants or changes change access", m.FullName())
			}
			check(m.Input())
		}
	}
	if methods == 0 {
		t.Fatal("no RPCs inspected")
	}
}
