//go:build gui

package guitest_test

import (
	"context"
	"encoding/json/jsontext"
	"image"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases/history"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestSceneResumeWaitsForLocalLaneBeforeContactingOtherEndpoints(t *testing.T) {
	assets, err := guitest.LoadAssets()
	require(t, err)
	c := sceneCase(t, history.Cases(), "resume/empty/list")
	synctest.Test(t, func(t *testing.T) {
		sc := c.Scene
		sc.Size, sc.Theme = image.Pt(1280, 800), theme.Night
		before := make(chan []client.EndpointStatus, 1)
		sc.Setup = func(f *guitest.Fixture) error {
			if err := c.Scene.Setup(f); err != nil {
				return err
			}
			f.Statuses = append(f.Statuses, client.EndpointStatus{ID: "studio", Label: "Studio", Kind: client.EndpointDaemon, Phase: client.PhaseIdle})
			var listing atomic.Bool
			f.Handlers["thread/list"] = func(ctx context.Context, _ jsontext.Value) (any, error) {
				if listing.CompareAndSwap(false, true) {
					synctest.Wait()
					before <- f.Endpoints()
				}
				return rpc.ThreadListResponse{Data: f.Threads}, ctx.Err()
			}
			return nil
		}

		r, err := guitest.New(t, assets, sc)
		require(t, err)
		requireEmptyLocalReady(t, r)
		pending := <-before
		if pending[0].Phase != client.PhaseConnected || pending[1].Phase != client.PhaseIdle {
			t.Fatalf("before Local's first page, got Local %v and Studio %v; only Local should be connected", pending[0].Phase, pending[1].Phase)
		}
		c.Exercise(t, r)
		synctest.Wait()
		if got := r.Fixture.Endpoints()[1].Phase; got != client.PhaseConnected {
			t.Fatalf("Resume did not connect Studio after Local's first page: %v", got)
		}
	})
}

func requireEmptyLocalReady(t *testing.T, r *guitest.Rig) {
	t.Helper()
	ep := r.View.Endpoints()[0]
	if !ep.Live || ep.Config.Model == "" || len(ep.Models) == 0 || ep.Settings == nil || ep.SettingsErr != nil {
		t.Fatalf("Resume returned before Local was ready: %+v", ep)
	}
	if lane := r.View.Lane(guitest.EndpointID); !lane.Loaded || lane.Loading || lane.Err != nil {
		t.Fatalf("Resume returned with an unsettled Local lane: %+v", lane)
	}
}
