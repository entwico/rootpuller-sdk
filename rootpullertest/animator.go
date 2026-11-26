package rootpullertest

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/emptypb"

	rootpullersdk "github.com/entwico/rootpuller-sdk"
	"github.com/entwico/rootpuller-sdk/animator"
	animatorpb "github.com/entwico/rootpuller-sdk/internal/gen/proto/com/entwico/rootpuller/animator"
	"github.com/entwico/rootpuller-sdk/internal/gen/proto/com/entwico/rootpuller/animator/animatorconnect"
	commonpb "github.com/entwico/rootpuller-sdk/internal/gen/proto/com/entwico/rootpuller/common"
	"github.com/entwico/rootpuller-sdk/internal/streamio"
)

// Animator is a facade-typed fake AnimatorService. It enforces the wire
// protocol strictly, mirroring the real server: the config frame first and
// exactly once, then at least one chunk of at most 2 MiB, with a model named
// *.glb, and at least one motion with a prompt.
//
// A nil AnimateFunc answers with a canned result: one clip per motion and
// take, named and seeded the way the real server does it, a two-joint
// skeleton carrying the labels that were sent, and the upload itself as the
// Model (the fake does not animate anything). Progress frames are streamed
// before the result, the way the real server interleaves them.
type Animator struct {
	// AnimateFunc answers AnimateModel with the reassembled upload and the
	// decoded options (callbacks excluded). The returned Animation is
	// streamed as its metadata and its Model file.
	AnimateFunc func(model rootpullersdk.File, opts animator.Options) (*animator.Animation, error)

	// Capabilities is returned by GetCapabilities; nil synthesizes a
	// permissive default.
	Capabilities *animator.Capabilities

	// Progress frames streamed before each result.
	Progress []animator.Progress
}

func (f *Animator) register(mux *http.ServeMux) {
	mux.Handle(animatorconnect.NewAnimatorServiceHandler(&animatorHandler{fake: f}))
}

type animatorHandler struct {
	animatorconnect.UnimplementedAnimatorServiceHandler

	fake *Animator
}

// Animator-specific protocol-violation sentinels.
var (
	errNoMotions   = errors.New("at least one motion is needed")
	errEmptyPrompt = errors.New("a motion needs a prompt")
	errTakesTooFew = errors.New("takes must be at least 1")
)

const (
	cannedAnimatorSeed = 314159
	cannedClipFrames   = 60
)

var animatorStageToProto = map[animator.Stage]animatorpb.AnimateProgress_Stage{
	animator.StageUnspecified: animatorpb.AnimateProgress_STAGE_UNSPECIFIED,
	animator.StageQueued:      animatorpb.AnimateProgress_STAGE_QUEUED,
	animator.StageLoading:     animatorpb.AnimateProgress_STAGE_LOADING,
	animator.StagePreparing:   animatorpb.AnimateProgress_STAGE_PREPARING,
	animator.StageGenerating:  animatorpb.AnimateProgress_STAGE_GENERATING,
	animator.StageExporting:   animatorpb.AnimateProgress_STAGE_EXPORTING,
}

func animatorOptionsFromProto(o *animatorpb.AnimateOptions) animator.Options {
	motions := make([]animator.Motion, 0, len(o.GetMotions()))
	for _, m := range o.GetMotions() {
		motions = append(motions, animator.Motion{Prompt: m.GetPrompt(), Name: m.GetName()})
	}

	opts := animator.Options{
		Motions:  motions,
		Takes:    intPtr(o.Takes), //nolint:protogetter // presence matters
		Guidance: o.Guidance,
		Seed:     o.Seed,
		Labels:   o.GetLabels(),
	}

	if f := o.GetFacing(); f != nil {
		opts.Facing = &animator.Facing{Right: f.GetRight(), Left: f.GetLeft(), BodyAxis: f.GetBodyAxis()}
	}

	return opts
}

func (h *animatorHandler) AnimateModel(
	_ context.Context,
	stream *connect.BidiStream[animatorpb.AnimateModelRequest, animatorpb.AnimateModelResponse],
) error {
	cfg, model, err := receiveAnimateUpload(stream)
	if err != nil {
		return err
	}

	opts := animatorOptionsFromProto(cfg.GetOptions())
	if err := checkAnimatorOptions(opts); err != nil {
		return err
	}

	animation := cannedAnimation(model, opts)

	if h.fake.AnimateFunc != nil {
		got, err := h.fake.AnimateFunc(model, opts)
		if err != nil {
			return err
		}

		animation = got
	}

	for _, p := range h.fake.Progress {
		err := stream.Send(&animatorpb.AnimateModelResponse{
			Event: &animatorpb.AnimateModelResponse_Progress{Progress: &animatorpb.AnimateProgress{
				Stage:         animatorStageToProto[p.Stage],
				Completed:     p.Completed,
				Total:         p.Total,
				QueuePosition: int32(p.QueuePosition), //nolint:gosec // test-fixture positions fit int32
			}},
		})
		if err != nil {
			return err
		}
	}

	metadata := &animatorpb.AnimateModelResponse{
		Event: &animatorpb.AnimateModelResponse_Metadata{Metadata: animateMetadataToProto(animation)},
	}
	if err := stream.Send(metadata); err != nil {
		return err
	}

	return SendFileChunks(&animation.Model, func(chunk *commonpb.FileChunk) error {
		return stream.Send(&animatorpb.AnimateModelResponse{Event: &animatorpb.AnimateModelResponse_File{File: chunk}})
	})
}

func checkAnimatorOptions(opts animator.Options) error {
	if len(opts.Motions) == 0 {
		return invalidArgument(errNoMotions)
	}

	for _, m := range opts.Motions {
		if strings.TrimSpace(m.Prompt) == "" {
			return invalidArgument(errEmptyPrompt)
		}
	}

	if opts.Takes != nil && *opts.Takes < 1 {
		return invalidArgument(errTakesTooFew)
	}

	return nil
}

// receiveAnimateUpload reads the config frame and the model's chunks,
// enforcing their order.
func receiveAnimateUpload(
	stream *connect.BidiStream[animatorpb.AnimateModelRequest, animatorpb.AnimateModelResponse],
) (*animatorpb.AnimateConfig, rootpullersdk.File, error) {
	var (
		cfg   *animatorpb.AnimateConfig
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
		case *animatorpb.AnimateModelRequest_Config:
			if cfg != nil {
				return nil, model, invalidArgument(errDuplicateParamsFrame)
			}

			cfg = frame.Config

		case *animatorpb.AnimateModelRequest_Chunk:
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

// cannedAnimation is the nil-hook result: the clips the real server would
// name and seed, a root with one child, and the upload returned as the model.
func cannedAnimation(model rootpullersdk.File, opts animator.Options) *animator.Animation {
	seed := int64(cannedAnimatorSeed)
	if opts.Seed != nil {
		seed = *opts.Seed
	}

	takes := 1
	if opts.Takes != nil {
		takes = *opts.Takes
	}

	guidance := 3.0
	if opts.Guidance != nil {
		guidance = *opts.Guidance
	}

	clips := make([]animator.Clip, 0, len(opts.Motions)*takes)

	for i, m := range opts.Motions {
		name := m.Name
		if name == "" {
			name = "clip_" + strconv.Itoa(i)
		}

		for take := range takes {
			clipName := name
			if takes > 1 {
				clipName = name + "_" + strconv.Itoa(take+1)
			}

			clips = append(clips, animator.Clip{Name: clipName, Prompt: m.Prompt, Seed: seed + int64(take), Frames: cannedClipFrames})
		}
	}

	joints := []animator.Joint{{Name: "bone_0", Parent: -1, Y: 1}, {Name: "bone_1", Parent: 0, Y: 1.5}}
	for i := range joints {
		label, ok := opts.Labels[joints[i].Name]
		joints[i].Label, joints[i].Unlabelled = label, !ok

		if !ok {
			joints[i].Label = "Bone"
		}
	}

	animation := &animator.Animation{
		Seed:           seed,
		Guidance:       guidance,
		Clips:          clips,
		FPS:            30,
		Joints:         joints,
		ProcessingTime: 2 * time.Second,
		Model:          rootpullersdk.File{Name: "animated.glb", MIMEType: "model/gltf-binary", Data: model.Data},
	}

	if opts.Facing != nil {
		animation.Facing = *opts.Facing
	}

	return animation
}

func animateMetadataToProto(a *animator.Animation) *animatorpb.AnimateMetadata {
	clips := make([]*animatorpb.Clip, 0, len(a.Clips))
	for _, c := range a.Clips {
		clips = append(clips, &animatorpb.Clip{Name: c.Name, Prompt: c.Prompt, Seed: c.Seed, Frames: int32(c.Frames)}) //nolint:gosec // test-fixture counts fit int32
	}

	joints := make([]*animatorpb.Joint, 0, len(a.Joints))
	for _, j := range a.Joints {
		joints = append(joints, &animatorpb.Joint{
			Name:       j.Name,
			Parent:     int32(j.Parent), //nolint:gosec // test-fixture indexes fit int32
			Label:      j.Label,
			Unlabelled: j.Unlabelled,
			X:          j.X,
			Y:          j.Y,
			Z:          j.Z,
		})
	}

	return &animatorpb.AnimateMetadata{
		Seed:             a.Seed,
		Guidance:         a.Guidance,
		Clips:            clips,
		Fps:              int32(a.FPS), //nolint:gosec // test-fixture rates fit int32
		Joints:           joints,
		Facing:           &animatorpb.Facing{Right: a.Facing.Right, Left: a.Facing.Left, BodyAxis: a.Facing.BodyAxis},
		Notes:            a.Notes,
		ProcessingTimeMs: a.ProcessingTime.Milliseconds(),
	}
}

func (h *animatorHandler) GetCapabilities(
	_ context.Context,
	_ *connect.Request[emptypb.Empty],
) (*connect.Response[animatorpb.Capabilities], error) {
	c := h.capabilities()

	return connect.NewResponse(&animatorpb.Capabilities{
		Model:           c.Model,
		ModelRevision:   c.ModelRevision,
		CodeRevision:    c.CodeRevision,
		Formats:         c.Formats,
		MaxModelBytes:   c.MaxModelBytes,
		MinJoints:       int32(c.MinJoints),      //nolint:gosec // test-fixture counts fit int32
		MaxJoints:       int32(c.MaxJoints),      //nolint:gosec // test-fixture counts fit int32
		MaxMotions:      int32(c.MaxMotions),     //nolint:gosec // test-fixture counts fit int32
		MaxTakes:        int32(c.MaxTakes),       //nolint:gosec // test-fixture counts fit int32
		MaxClips:        int32(c.MaxClips),       //nolint:gosec // test-fixture counts fit int32
		MaxPromptChars:  int32(c.MaxPromptChars), //nolint:gosec // test-fixture counts fit int32
		DefaultGuidance: c.DefaultGuidance,
		MinGuidance:     c.MinGuidance,
		MaxGuidance:     c.MaxGuidance,
		ClipFrames:      int32(c.ClipFrames), //nolint:gosec // test-fixture counts fit int32
		Fps:             int32(c.FPS),        //nolint:gosec // test-fixture rates fit int32
	}), nil
}

func (h *animatorHandler) capabilities() *animator.Capabilities {
	if h.fake.Capabilities != nil {
		return h.fake.Capabilities
	}

	return &animator.Capabilities{
		Model:           "Linzhan/UniMate/unimate_uniml3d_f60_v3",
		ModelRevision:   fakeRevision,
		CodeRevision:    fakeRevision,
		Formats:         []string{".glb"},
		MaxModelBytes:   100 << 20,
		MinJoints:       2,
		MaxJoints:       70,
		MaxMotions:      8,
		MaxTakes:        8,
		MaxClips:        16,
		MaxPromptChars:  300,
		DefaultGuidance: 3,
		MinGuidance:     1.1,
		MaxGuidance:     10,
		ClipFrames:      cannedClipFrames,
		FPS:             30,
	}
}
