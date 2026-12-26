package scheduler

import "testing"

func TestRunWrapperHandler_Creation(t *testing.T) {
	handler := &RunWrapperHandler{}
	if *handler != (RunWrapperHandler{}) {
		t.Fatal("expected a newly created RunWrapperHandler to have its zero value")
	}
}
