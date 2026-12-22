package vector

import "github.com/zqk-os/zqk/pkg/events"

func (r *Registry) evaluationDependenciesLocked() (Evaluator, string, events.EventBus) {
	return r.evaluator, r.projectRoot, r.bus
}
