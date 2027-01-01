package main

import "testing"

func TestModelsScaffoldHandlersDeclared(t *testing.T) {
	app := &App{}
	if app.handleModels == nil || app.handleModelDetail == nil {
		t.Fatal("model page handlers are not declared")
	}
}
