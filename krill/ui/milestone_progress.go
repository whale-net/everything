// The selected container's direct progress: reported status, its own task
// counts, and its directly associated unshipped items, each from its own read
// so one failure never reads as zero or completion in another.
package main

import (
	"strconv"

	"github.com/whale-net/everything/krill/ui/pages"
)

// containerProgress is the one direct-progress view model shared by the
// overview summary, the Delivery tab count and the properties rail.
type containerProgress struct {
	Status string

	Tasks          pages.ProgressCell
	Unshipped      int
	UnshippedTotal int
	UnshippedError string

	StatusDisagrees     bool
	TasksAllDoneWarning string
}

// containerProgressOf assembles that direct progress from the container's own
// reads. A missing or failed read stays an error sentence, never zero.
func containerProgressOf(c taskContainer, reads milestoneRailReads) containerProgress {
	p := containerProgress{
		Status: string(c.Status),
		Tasks:  milestoneRailTasksCell(reads),
	}

	b := reads.Delivery
	if b == nil {
		p.UnshippedError = deliveryReadUnavailable
		return p
	}
	if b.Error != "" {
		p.UnshippedError = b.Error
		return p
	}

	p.Unshipped = len(b.Unshipped)
	p.UnshippedTotal = len(b.Shipped) + len(b.Unshipped)
	p.StatusDisagrees = b.StatusDisagrees

	// Done tasks paired with outstanding items is a real disagreement worth
	// flagging, but only when both counts were actually read.
	if p.Tasks.ProgressError == "" && p.Tasks.HasTasks() && p.Tasks.IsComplete() && p.Unshipped > 0 {
		item, verb := "items", "remain"
		if p.Unshipped == 1 {
			item, verb = "item", "remains"
		}
		p.TasksAllDoneWarning = "All tasks are done, but " + strconv.Itoa(p.Unshipped) +
			" associated " + item + " " + verb + " unshipped."
	}
	return p
}

// deliveryReadUnavailable is the sentence used when a container's breakdown
// was never read at all, distinct from an empty scope.
const deliveryReadUnavailable = "Associated items could not be read. See the logs."
