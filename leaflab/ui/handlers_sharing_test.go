package main

import "testing"

func TestSharingScaffoldHandlersDeclared(t *testing.T) {
	app := &App{}
	if app.handleSharing == nil || app.handleShareBoard == nil || app.handleWithdrawShare == nil || app.handleRemoveShare == nil {
		t.Fatal("sharing handlers are not declared")
	}
}
