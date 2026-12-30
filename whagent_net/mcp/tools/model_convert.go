package tools

import pb "github.com/whale-net/everything/whagent_net/protos"

// ModelDefinitionOutput is one model definition as the model tools return it.
type ModelDefinitionOutput struct {
	ID       string `json:"id" jsonschema:"The model definition's ID"`
	Name     string `json:"name" jsonschema:"Unique name"`
	Model    string `json:"model" jsonschema:"Model ID sent to the provider"`
	Provider string `json:"provider" jsonschema:"JSON-encoded provider-routing preferences"`
	Retired  bool   `json:"retired,omitempty" jsonschema:"Set when retired"`
}

func modelDefinitionOutput(d *pb.ModelDefinition) ModelDefinitionOutput {
	return ModelDefinitionOutput{
		ID: d.GetId(), Name: d.GetName(), Model: d.GetModel(),
		Provider: d.GetProvider(), Retired: d.GetRetired(),
	}
}
