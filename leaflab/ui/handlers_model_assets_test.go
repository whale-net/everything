package main

import "testing"

func TestModelsCSPDeclared(t *testing.T) {
	if modelsCSP == "" {
		t.Fatal("modelsCSP is empty")
	}
}
