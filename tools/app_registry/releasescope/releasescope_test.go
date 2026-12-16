package releasescope

import pb "github.com/whale-net/everything/tools/app_registry/protos"

// The generated registry client must satisfy the narrow interface.
var _ CatalogClient = pb.AppRegistryClient(nil)
