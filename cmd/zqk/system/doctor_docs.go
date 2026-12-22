package system

import (
	"context"

	doctorsvc "github.com/zqk-os/zqk/pkg/systemservice/doctor"
)

const doctorCheckDocs = doctorsvc.CheckDocs

func checkDoctorDocs(ctx context.Context, projectRoot string) DoctorCheck {
	return doctorsvc.CheckDocsFunc(ctx, projectRoot)
}

func remediateDoctorDocs(ctx context.Context, projectRoot string) (string, error) {
	return doctorsvc.RemediateDocsFunc(ctx, projectRoot)
}
