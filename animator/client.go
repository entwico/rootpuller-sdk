// Package animator wraps com.entwico.rootpuller.animator.AnimatorService:
// text-described motion for a rigged 3D model (UniMate), and capability
// discovery.
//
// AnimateModel uploads a rigged binary glTF with a list of motion descriptions
// and returns the model with one animation clip per description and take. One
// task runs at a time per deployment and takes seconds per clip, plus the time
// to wake a sleeping deployment; the call streams progress through its
// options' OnProgress.
package animator

import (
	"context"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/emptypb"

	rootpullersdk "github.com/entwico/rootpuller-sdk"
	"github.com/entwico/rootpuller-sdk/internal/apierr"
	animatorpb "github.com/entwico/rootpuller-sdk/internal/gen/proto/com/entwico/rootpuller/animator"
	"github.com/entwico/rootpuller-sdk/internal/gen/proto/com/entwico/rootpuller/animator/animatorconnect"
	commonpb "github.com/entwico/rootpuller-sdk/internal/gen/proto/com/entwico/rootpuller/common"
	"github.com/entwico/rootpuller-sdk/internal/streamio"
	"github.com/entwico/rootpuller-sdk/internal/transport"
)

// Service is the animator client.
type Service struct {
	rpc        animatorconnect.AnimatorServiceClient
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
	s.rpc = animatorconnect.NewAnimatorServiceClient(core.HTTPClient, core.BaseURL, core.ClientOpts...)

	return s
}

// AnimateModel animates a rigged model: model is a binary glTF (.glb) with a
// mesh skinned to a skeleton, and opts.Motions say what it should do. The
// result holds the clips, the skeleton as it was labelled, and the animated
// model.
//
// The call is the job: it returns when the task is done, and cancelling ctx
// cancels it on the server. Allow for waking a sleeping deployment (minutes)
// in ctx's deadline, and use opts.OnProgress to see where it is.
func (s *Service) AnimateModel(ctx context.Context, model rootpullersdk.Upload, opts *Options) (*Animation, error) {
	if opts == nil {
		opts = &Options{}
	}

	ctx = transport.EnsureDeployment(ctx, s.deployment)
	procedure := animatorconnect.AnimatorServiceAnimateModelProcedure

	frames := streamio.Frames(
		&animatorpb.AnimateModelRequest{
			Frame: &animatorpb.AnimateModelRequest_Config{Config: &animatorpb.AnimateConfig{Options: opts.toProto()}},
		},
		streamio.FileChunkFrames(model, func(chunk *commonpb.FileChunk) *animatorpb.AnimateModelRequest {
			return &animatorpb.AnimateModelRequest{Frame: &animatorpb.AnimateModelRequest_Chunk{Chunk: chunk}}
		}),
	)

	var (
		animation *Animation
		collector streamio.FileCollector
	)

	err := streamio.UploadCollect(ctx, s.rpc.AnimateModel, procedure, frames, func(resp *animatorpb.AnimateModelResponse) error {
		switch event := resp.GetEvent().(type) {
		case *animatorpb.AnimateModelResponse_Progress:
			if opts.OnProgress != nil {
				opts.OnProgress(progressFromProto(event.Progress))
			}

		case *animatorpb.AnimateModelResponse_Metadata:
			animation = animationFromProto(event.Metadata)

		case *animatorpb.AnimateModelResponse_File:
			collector.Add(event.File)
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	if animation == nil {
		return nil, apierr.New(connect.CodeInternal,
			"server ended the animation without a metadata frame", procedure, 0, nil)
	}

	files, err := collector.Files()
	if err != nil {
		return nil, err
	}

	if len(files) != 1 {
		return nil, apierr.New(connect.CodeDataLoss,
			"server did not send exactly one animated model", procedure, 0, nil)
	}

	animation.Model = files[0]

	return animation, nil
}

// GetCapabilities reports what the deployment serves and the limits to
// design around.
func (s *Service) GetCapabilities(ctx context.Context) (*Capabilities, error) {
	ctx = transport.EnsureDeployment(ctx, s.deployment)

	resp, err := s.rpc.GetCapabilities(ctx, connect.NewRequest(&emptypb.Empty{}))
	if err != nil {
		return nil, transport.WrapError(err, animatorconnect.AnimatorServiceGetCapabilitiesProcedure)
	}

	return capabilitiesFromProto(resp.Msg), nil
}
