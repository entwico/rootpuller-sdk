package rootpullertest

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/emptypb"

	rootpullersdk "github.com/entwico/rootpuller-sdk"
	commonpb "github.com/entwico/rootpuller-sdk/internal/gen/proto/com/entwico/rootpuller/common"
	riggerpb "github.com/entwico/rootpuller-sdk/internal/gen/proto/com/entwico/rootpuller/rigger"
	"github.com/entwico/rootpuller-sdk/internal/gen/proto/com/entwico/rootpuller/rigger/riggerconnect"
	"github.com/entwico/rootpuller-sdk/internal/streamio"
	"github.com/entwico/rootpuller-sdk/rigger"
)

// Rigger is a facade-typed fake RiggerService. It enforces the wire protocol
// strictly, mirroring the real server: the config frame first and exactly
// once, then at least one chunk of at most 2 MiB, with a model named *.glb.
//
// A nil RigFunc answers with a canned two-joint rig whose Model is the upload
// itself (the fake does not rig anything). Progress frames are streamed
// before the result, the way the real server interleaves them.
type Rigger struct {
	// RigFunc answers RigModel with the reassembled upload and the decoded
	// options (callbacks excluded). The returned Rig is streamed as its
	// metadata and its Model file.
	RigFunc func(model rootpullersdk.File, opts rigger.Options) (*rigger.Rig, error)

	// Capabilities is returned by GetCapabilities; nil synthesizes a
	// permissive default.
	Capabilities *rigger.Capabilities

	// Progress frames streamed before each result.
	Progress []rigger.Progress
}

func (f *Rigger) register(mux *http.ServeMux) {
	mux.Handle(riggerconnect.NewRiggerServiceHandler(&riggerHandler{fake: f}))
}

type riggerHandler struct {
	riggerconnect.UnimplementedRiggerServiceHandler

	fake *Rigger
}

// Rigger-specific protocol-violation sentinels.
var (
	errMissingModelData = errors.New("missing model chunks")
	errNotAGLB          = errors.New("the model must be a binary glTF named *.glb")
)

const (
	cannedRiggerSeed = 271828
	fakeRevision     = "fake"
)

var riggerStageToProto = map[rigger.Stage]riggerpb.RigProgress_Stage{
	rigger.StageUnspecified:    riggerpb.RigProgress_STAGE_UNSPECIFIED,
	rigger.StageQueued:         riggerpb.RigProgress_STAGE_QUEUED,
	rigger.StageLoading:        riggerpb.RigProgress_STAGE_LOADING,
	rigger.StageGenerating:     riggerpb.RigProgress_STAGE_GENERATING,
	rigger.StageDecoding:       riggerpb.RigProgress_STAGE_DECODING,
	rigger.StagePostprocessing: riggerpb.RigProgress_STAGE_POSTPROCESSING,
	rigger.StageExporting:      riggerpb.RigProgress_STAGE_EXPORTING,
}

func riggerOptionsFromProto(o *riggerpb.RigOptions) rigger.Options {
	return rigger.Options{
		PreserveOriginal: o.PreserveOriginal,
		Postprocess:      o.GetPostprocess(),
		Seed:             o.Seed,
		Sampling:         riggerSamplingFromProto(o.GetSampling()),
	}
}

func riggerSamplingFromProto(s *riggerpb.SamplingOverrides) *rigger.Sampling {
	if s == nil {
		return nil
	}

	return &rigger.Sampling{
		Temperature:       s.Temperature,
		TopP:              s.TopP,
		TopK:              intPtr(s.TopK), //nolint:protogetter // presence matters
		RepetitionPenalty: s.RepetitionPenalty,
		NumBeams:          intPtr(s.NumBeams), //nolint:protogetter // presence matters
	}
}

func (h *riggerHandler) RigModel(
	_ context.Context,
	stream *connect.BidiStream[riggerpb.RigModelRequest, riggerpb.RigModelResponse],
) error {
	cfg, model, err := receiveRigUpload(stream)
	if err != nil {
		return err
	}

	opts := riggerOptionsFromProto(cfg.GetOptions())
	rig := cannedRig(model, opts)

	if h.fake.RigFunc != nil {
		got, err := h.fake.RigFunc(model, opts)
		if err != nil {
			return err
		}

		rig = got
	}

	for _, p := range h.fake.Progress {
		err := stream.Send(&riggerpb.RigModelResponse{
			Event: &riggerpb.RigModelResponse_Progress{Progress: &riggerpb.RigProgress{
				Stage:         riggerStageToProto[p.Stage],
				Completed:     p.Completed,
				Total:         p.Total,
				QueuePosition: int32(p.QueuePosition), //nolint:gosec // test-fixture positions fit int32
			}},
		})
		if err != nil {
			return err
		}
	}

	metadata := &riggerpb.RigModelResponse{
		Event: &riggerpb.RigModelResponse_Metadata{Metadata: rigMetadataToProto(rig)},
	}
	if err := stream.Send(metadata); err != nil {
		return err
	}

	return SendFileChunks(&rig.Model, func(chunk *commonpb.FileChunk) error {
		return stream.Send(&riggerpb.RigModelResponse{Event: &riggerpb.RigModelResponse_File{File: chunk}})
	})
}

// receiveRigUpload reads the config frame and the model's chunks, enforcing
// their order.
func receiveRigUpload(
	stream *connect.BidiStream[riggerpb.RigModelRequest, riggerpb.RigModelResponse],
) (*riggerpb.RigConfig, rootpullersdk.File, error) {
	var (
		cfg   *riggerpb.RigConfig
		model rootpullersdk.File
		seen  bool
	)

	for {
		req, err := stream.Receive()
		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return nil, model, err
		}

		switch frame := req.GetFrame().(type) {
		case *riggerpb.RigModelRequest_Config:
			if cfg != nil {
				return nil, model, invalidArgument(errDuplicateParamsFrame)
			}

			cfg = frame.Config

		case *riggerpb.RigModelRequest_Chunk:
			if cfg == nil {
				return nil, model, errBeforeParams("chunk")
			}

			if len(frame.Chunk.GetData()) > streamio.MaxChunkBytes {
				return nil, model, invalidArgument(errChunkTooLarge)
			}

			if err := appendChunk(&model, frame.Chunk); err != nil {
				return nil, model, err
			}

			seen = true

		default:
			return nil, model, invalidArgument(errUnexpectedVariant)
		}
	}

	if cfg == nil {
		return nil, model, invalidArgument(errMissingParams)
	}

	if !seen {
		return nil, model, invalidArgument(errMissingModelData)
	}

	if !strings.HasSuffix(model.Name, ".glb") {
		return nil, model, invalidArgument(errNotAGLB)
	}

	return cfg, model, nil
}

// cannedRig is the nil-hook result: a root with one child, and the upload
// returned as the model.
func cannedRig(model rootpullersdk.File, opts rigger.Options) *rigger.Rig {
	seed := int64(cannedRiggerSeed)
	if opts.Seed != nil {
		seed = *opts.Seed
	}

	return &rigger.Rig{
		Seed:             seed,
		Joints:           []rigger.Joint{{Name: "bone_0", Parent: -1}, {Name: "bone_1", Parent: 0}},
		MaxInfluences:    4,
		PreserveOriginal: opts.PreserveOriginal == nil || *opts.PreserveOriginal,
		Postprocess:      opts.Postprocess,
		ProcessingTime:   2 * time.Second,
		Model:            rootpullersdk.File{Name: "rigged.glb", MIMEType: "model/gltf-binary", Data: model.Data},
	}
}

func rigMetadataToProto(r *rigger.Rig) *riggerpb.RigMetadata {
	joints := make([]*riggerpb.Joint, 0, len(r.Joints))
	for _, j := range r.Joints {
		joints = append(joints, &riggerpb.Joint{Name: j.Name, Parent: int32(j.Parent)}) //nolint:gosec // test-fixture indexes fit int32
	}

	return &riggerpb.RigMetadata{
		Seed:             r.Seed,
		BoneCount:        int32(len(r.Joints)), //nolint:gosec // test-fixture counts fit int32
		Joints:           joints,
		VertexCount:      r.VertexCount,
		TriangleCount:    r.TriangleCount,
		MaxInfluences:    int32(r.MaxInfluences), //nolint:gosec // test-fixture counts fit int32
		PreserveOriginal: r.PreserveOriginal,
		Postprocess:      r.Postprocess,
		ProcessingTimeMs: r.ProcessingTime.Milliseconds(),
	}
}

func (h *riggerHandler) GetCapabilities(
	_ context.Context,
	_ *connect.Request[emptypb.Empty],
) (*connect.Response[riggerpb.Capabilities], error) {
	c := h.capabilities()

	return connect.NewResponse(&riggerpb.Capabilities{
		Model:         c.Model,
		ModelRevision: c.ModelRevision,
		CodeRevision:  c.CodeRevision,
		Formats:       c.Formats,
		MaxModelBytes: c.MaxModelBytes,
		MaxVertices:   c.MaxVertices,
		MaxTriangles:  c.MaxTriangles,
		SamplingDefaults: &riggerpb.SamplingDefaults{
			Temperature:       c.SamplingDefaults.Temperature,
			TopP:              c.SamplingDefaults.TopP,
			TopK:              int32(c.SamplingDefaults.TopK), //nolint:gosec // test-fixture counts fit int32
			RepetitionPenalty: c.SamplingDefaults.RepetitionPenalty,
			NumBeams:          int32(c.SamplingDefaults.NumBeams), //nolint:gosec // test-fixture counts fit int32
		},
		MaxBeams:      int32(c.MaxBeams), //nolint:gosec // test-fixture counts fit int32
		Postprocess:   c.Postprocess,
		MaxInfluences: int32(c.MaxInfluences), //nolint:gosec // test-fixture counts fit int32
	}), nil
}

func (h *riggerHandler) capabilities() *rigger.Capabilities {
	if h.fake.Capabilities != nil {
		return h.fake.Capabilities
	}

	return &rigger.Capabilities{
		Model:         "VAST-AI/SkinTokens",
		ModelRevision: fakeRevision,
		CodeRevision:  fakeRevision,
		Formats:       []string{".glb"},
		MaxModelBytes: 100 << 20,
		MaxVertices:   300000,
		MaxTriangles:  500000,
		SamplingDefaults: rigger.SamplingDefaults{
			Temperature: 1, TopP: 0.95, TopK: 5, RepetitionPenalty: 2, NumBeams: 10,
		},
		MaxBeams:      10,
		Postprocess:   true,
		MaxInfluences: 4,
	}
}
