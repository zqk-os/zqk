package system

import (
	"github.com/zqk-os/zqk/pkg/systemcheck/integrity"
)

type objectComplianceDelta = integrity.ObjectComplianceDelta

var (
	loadObjectComplianceSnapshot  = integrity.LoadObjectComplianceSnapshot
	classifyObjectComplianceTrend = integrity.ClassifyObjectComplianceTrend
)
