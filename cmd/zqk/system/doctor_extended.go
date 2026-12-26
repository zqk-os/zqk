package system

import (
	"context"

	brokercmd "github.com/zqk-os/zqk/cmd/zqk/broker"
	doctorsvc "github.com/zqk-os/zqk/pkg/systemservice/doctor"
)

const (
	doctorCheckBroker = doctorsvc.CheckBroker
	doctorCheckFeed   = doctorsvc.CheckFeed
)

// probeBrokerForDoctor adapts cmd/zqk/broker.RunDoctor to the doctor service contract
// so pkg/systemservice/doctor carries zero cmd/zqk/* imports.
func probeBrokerForDoctor(ctx context.Context, projectRoot string) doctorsvc.BrokerProbeResult {
	report := brokercmd.RunDoctor(ctx, projectRoot, emptyValue)
	return doctorsvc.BrokerProbeResult{
		SocketExists: report.Socket.Exists,
		GrantsDetail: report.CapabilityGrants.Detail,
		Failures:     report.Failures,
		Warnings:     report.Warnings,
	}
}

func checkDoctorBroker(ctx context.Context, projectRoot string) DoctorCheck {
	return doctorsvc.CheckBrokerWithProbe(ctx, projectRoot, probeBrokerForDoctor)
}

func checkDoctorFeed(ctx context.Context, projectRoot string) DoctorCheck {
	return doctorsvc.CheckFeedFunc(ctx, projectRoot)
}
