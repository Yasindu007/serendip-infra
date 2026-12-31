package openchoreo

import (
	"testing"

	"github.com/serendip-infra/serendip-infra/providers/internal/helm/helmtest"
)

func TestChart_Requests(t *testing.T) {
	helmtest.Requests(t, helmtest.Rendered(t, helmInstallArgs()))
}
