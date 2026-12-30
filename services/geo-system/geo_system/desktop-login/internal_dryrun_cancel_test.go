package main

import "testing"

func TestInternalDryRunCancellationKeepsNonFailureState(t *testing.T) {
	coordinator := &PublishCoordinator{view: PublishAgentView{Active: true, Status: "running"}}
	result := finishInternalDryRunCancelled(coordinator, &InternalDryRunResult{PlatformCode: "sohu", Status: "running"})
	if result.Status != "cancelled" || result.PlatformCode != "sohu" {
		t.Fatalf("unexpected cancelled result: %+v", result)
	}
	if coordinator.view.Active || coordinator.view.Status != "cancelled" || coordinator.view.LastError != "" || coordinator.view.CurrentStep != "模拟已取消，未进入最终提交" {
		t.Fatalf("cancellation must not show an offline or platform failure: %+v", coordinator.view)
	}
}
