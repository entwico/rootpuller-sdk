// Package rigger wraps com.entwico.rootpuller.rigger.RiggerService: a
// skeleton and skin weights for a static 3D model (SkinTokens), and
// capability discovery.
//
// RigModel uploads a binary glTF and returns the same model rigged: a joint
// hierarchy plus per-vertex skin weights, texture and scale kept. One rig
// runs at a time per deployment and takes seconds to a minute, plus the time
// to wake a sleeping deployment; the call streams progress through its
// options' OnProgress.
package rigger

import (
	"context"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/emptypb"

	rootpullersdk "github.com/entwico/rootpuller-sdk"
	"github.com/entwico/rootpuller-sdk/internal/apierr"
	commonpb "github.com/entwico/rootpuller-sdk/internal/gen/proto/com/entwico/rootpuller/common"
	riggerpb "github.com/entwico/rootpuller-sdk/internal/gen/proto/com/entwico/rootpuller/rigger"
	"github.com/entwico/rootpuller-sdk/internal/gen/proto/com/entwico/rootpuller/rigger/riggerconnect"
	"github.com/entwico/rootpuller-sdk/internal/streamio"
	"github.com/entwico/rootpuller-sdk/internal/transport"
)

// Service is the rigger client.
type Service struct {
	rpc        riggerconnect.RiggerServiceClient
	deployment string
}

// Option configures a Service at construction.
type Option func(*Service)

// WithDeployment routes this service's calls at a named rootpuller
// deployment. A per-call rootpullersdk.ContextWithDeployment overrides it.
func WithDeployment(name string) Option {
	return func(s *Service) { s.deployment = name }
}

// NewService builds a Service on an existing SDK client.
func NewService(sdk *rootpullersdk.Client, opts ...Option) *Service {
	s := &Service{}
	for _, opt := range opts {
		opt(s)
	}

	core := sdk.TransportCore()
	s.rpc = riggerconnect.NewRiggerServiceClient(core.HTTPClient, core.BaseURL, core.ClientOpts...)

	return s
}

// RigModel rigs a static model: model is a binary glTF (.glb) with one or
// more meshes and no skin. The result holds the skeleton and the rigged
// model.
//
// The call is the job: it returns when the rig is done, and cancelling ctx
// cancels it on the server. Allow for waking a sleeping deployment (minutes)
// in ctx's deadline, and use opts.OnProgress to see where it is.
func (s *Service) RigModel(ctx context.Context, model rootpullersdk.Upload, opts *Options) (*Rig, error) {
	if opts == nil {
		opts = &Options{}
	}

	ctx = transport.EnsureDeployment(ctx, s.deployment)
	procedure := riggerconnect.RiggerServiceRigModelProcedure

	frames := streamio.Frames(
		&riggerpb.RigModelRequest{
			Frame: &riggerpb.RigModelRequest_Config{Config: &riggerpb.RigConfig{Options: opts.toProto()}},
		},
		streamio.FileChunkFrames(model, func(chunk *commonpb.FileChunk) *riggerpb.RigModelRequest {
			return &riggerpb.RigModelRequest{Frame: &riggerpb.RigModelRequest_Chunk{Chunk: chunk}}
		}),
	)

	var (
		rig       *Rig
		collector streamio.FileCollector
	)

	err := streamio.UploadCollect(ctx, s.rpc.RigModel, procedure, frames, func(resp *riggerpb.RigModelResponse) error {
		switch event := resp.GetEvent().(type) {
		case *riggerpb.RigModelResponse_Progress:
			if opts.OnProgress != nil {
				opts.OnProgress(progressFromProto(event.Progress))
			}

		case *riggerpb.RigModelResponse_Metadata:
			rig = rigFromProto(event.Metadata)

		case *riggerpb.RigModelResponse_File:
			collector.Add(event.File)
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	if rig == nil {
		return nil, apierr.New(connect.CodeInternal,
			"server ended the rig without a metadata frame", procedure, 0, nil)
	}

	files, err := collector.Files()
	if err != nil {
		return nil, err
	}

	if len(files) != 1 {
		return nil, apierr.New(connect.CodeDataLoss,
			"server did not send exactly one rigged model", procedure, 0, nil)
	}

	rig.Model = files[0]

	return rig, nil
}

// GetCapabilities reports what the deployment serves and the limits to
// design around.
func (s *Service) GetCapabilities(ctx context.Context) (*Capabilities, error) {
	ctx = transport.EnsureDeployment(ctx, s.deployment)

	resp, err := s.rpc.GetCapabilities(ctx, connect.NewRequest(&emptypb.Empty{}))
	if err != nil {
		return nil, transport.WrapError(err, riggerconnect.RiggerServiceGetCapabilitiesProcedure)
	}

	return capabilitiesFromProto(resp.Msg), nil
}
