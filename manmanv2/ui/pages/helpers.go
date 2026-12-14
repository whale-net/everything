package pages

import (
	"fmt"

	"github.com/whale-net/everything/libs/go/htmxui"
	"github.com/whale-net/everything/manmanv2/ui/components"
)

// statusBadgeVariant is the pages package's entry point into
// components.StatusBadgeVariant (#1008, FR7): pages already normalize raw
// server/session/workshop-install state into the same status-key
// vocabulary ("online", "success", "danger", ...) the pre-migration
// badgeClasses(status) switch consumed, via their own
// serverStatusVariant/sessionStatusVariant/installStatusVariant helpers or
// (for sgc/session detail's own Status field) the raw enum string
// directly. This just forwards that key to the shared mapping so every
// page's status badge stays on one colour table instead of each page
// re-deriving its own.
func statusBadgeVariant(status string) htmxui.BadgeVariant {
	return components.StatusBadgeVariant(status)
}
