package rigger

import (
	"time"

	rootpullersdk "github.com/entwico/rootpuller-sdk"
	riggerpb "github.com/entwico/rootpuller-sdk/internal/gen/proto/com/entwico/rootpuller/rigger"
)

// Sampling overrides the generation's sampling. Nil fields keep the model's
// defaults (Capabilities reports them).
type Sampling struct {
	Temperature       *float64 // (0, 2]
	TopP              *float64 // (0, 1]
	TopK              *int     // 1–200
	RepetitionPenalty *float64 // 0.5–3
	// NumBeams trades time and memory for a more likely rig; at most
	// Capabilities.MaxBeams.
	NumBeams *int
}

func (s *Sampling) toProto() *riggerpb.SamplingOverrides {
	if s == nil {
		return nil
	}

	return &riggerpb.SamplingOverrides{
		Temperature:       s.Temperature,
		TopP:              s.TopP,
		TopK:              int32Ptr(s.TopK),
		RepetitionPenalty: s.RepetitionPenalty,
		NumBeams:          int32Ptr(s.NumBeams),
	}
}

func int32Ptr(p *int) *int32 {
	if p == nil {
		return nil
	}

	v := int32(*p) //nolint:gosec // sampling counts fit int32

	return &v
}

// SamplingDefaults is the model's effective sampling, so a caller can build
// override forms without hard-coding the model's numbers.
type SamplingDefaults struct {
	Temperature       float64
	TopP              float64
	TopK              int
	RepetitionPenalty float64
	NumBeams          int
}

func samplingDefaultsFromProto(d *riggerpb.SamplingDefaults) SamplingDefaults {
	return SamplingDefaults{
		Temperature:       d.GetTemperature(),
		TopP:              d.GetTopP(),
		TopK:              int(d.GetTopK()),
		RepetitionPenalty: d.GetRepetitionPenalty(),
		NumBeams:          int(d.GetNumBeams()),
	}
}

// Stage names one phase of a rig.
type Stage string

const (
	StageUnspecified    Stage = ""
	StageQueued         Stage = "queued"
	StageLoading        Stage = "loading"
	StageGenerating     Stage = "generating"
	StageDecoding       Stage = "decoding"
	StagePostprocessing Stage = "postprocessing"
	StageExporting      Stage = "exporting"
)

var stageFromProto = map[riggerpb.RigProgress_Stage]Stage{
	riggerpb.RigProgress_STAGE_UNSPECIFIED:    StageUnspecified,
	riggerpb.RigProgress_STAGE_QUEUED:         StageQueued,
	riggerpb.RigProgress_STAGE_LOADING:        StageLoading,
	riggerpb.RigProgress_STAGE_GENERATING:     StageGenerating,
	riggerpb.RigProgress_STAGE_DECODING:       StageDecoding,
	riggerpb.RigProgress_STAGE_POSTPROCESSING: StagePostprocessing,
	riggerpb.RigProgress_STAGE_EXPORTING:      StageExporting,
}

// Progress is one periodic update from a running rig. Total is zero while a
// stage cannot know its length: the generation ends when the model decides
// the rig is complete, and Completed counts its tokens.
type Progress struct {
	Stage     Stage
	Completed int64
	Total     int64
	// QueuePosition is how many rigs run or wait ahead of this one.
	QueuePosition int
}

func progressFromProto(p *riggerpb.RigProgress) Progress {
	progress := Progress{
		Stage:         stageFromProto[p.GetStage()],
		Completed:     p.GetCompleted(),
		Total:         p.GetTotal(),
		QueuePosition: int(p.GetQueuePosition()),
	}
	if progress.Stage == "" {
		progress.Stage = Stage(p.GetStage().String())
	}

	return progress
}

// Options tunes RigModel. The zero value rigs with the model's defaults onto
// the original model, with a server-chosen seed.
type Options struct {
	// PreserveOriginal keeps the input's textures, materials and scale on the
	// result. Nil keeps the server default (true); false returns the
	// normalized, untextured mesh the model sees.
	PreserveOriginal *bool

	// Postprocess runs a voxel clean-up of the skin weights. Optional
	// equipment (Capabilities.Postprocess); without it the call fails with
	// FAILED_PRECONDITION.
	Postprocess bool

	// Seed usually reproduces a rig on the same weights and GPU type. Nil: the
	// server picks one and reports it in Rig.Seed.
	Seed *int64

	Sampling *Sampling

	// OnProgress is called for every progress frame, on the consuming
	// goroutine.
	OnProgress func(Progress)
}

func (o *Options) toProto() *riggerpb.RigOptions {
	return &riggerpb.RigOptions{
		PreserveOriginal: o.PreserveOriginal,
		Postprocess:      o.Postprocess,
		Seed:             o.Seed,
		Sampling:         o.Sampling.toProto(),
	}
}

// Joint is one node of a generated skeleton.
type Joint struct {
	Name string
	// Parent is the index of the parent joint in Rig.Joints; -1 for the root.
	Parent int
}

// Rig is a rigged model: its skeleton, mesh size, and the file.
type Rig struct {
	Seed int64

	// Joints in hierarchy order: a parent comes before its children. They are
	// named bone_0 .. bone_N; naming them after body parts is the caller's job.
	Joints []Joint

	VertexCount   int64
	TriangleCount int64

	// MaxInfluences is the most joints influencing one vertex.
	MaxInfluences int

	PreserveOriginal bool
	Postprocess      bool
	ProcessingTime   time.Duration

	// Model is the rigged model as a binary glTF ("rigged.glb",
	// model/gltf-binary).
	Model rootpullersdk.File
}

func rigFromProto(m *riggerpb.RigMetadata) *Rig {
	joints := make([]Joint, 0, len(m.GetJoints()))
	for _, j := range m.GetJoints() {
		joints = append(joints, Joint{Name: j.GetName(), Parent: int(j.GetParent())})
	}

	return &Rig{
		Seed:             m.GetSeed(),
		Joints:           joints,
		VertexCount:      m.GetVertexCount(),
		TriangleCount:    m.GetTriangleCount(),
		MaxInfluences:    int(m.GetMaxInfluences()),
		PreserveOriginal: m.GetPreserveOriginal(),
		Postprocess:      m.GetPostprocess(),
		ProcessingTime:   time.Duration(m.GetProcessingTimeMs()) * time.Millisecond,
	}
}

// Capabilities describes what a deployment serves and the limits to design
// around. Fetch once at startup; refresh on reconnect.
type Capabilities struct {
	Model         string
	ModelRevision string
	// CodeRevision is the revision of the inference code the deployment runs.
	CodeRevision string

	// Formats are the accepted file extensions, e.g. ".glb".
	Formats []string

	MaxModelBytes int64
	MaxVertices   int64
	MaxTriangles  int64

	SamplingDefaults SamplingDefaults
	MaxBeams         int

	// Postprocess reports whether Options.Postprocess is served.
	Postprocess bool

	MaxInfluences int
}

func capabilitiesFromProto(c *riggerpb.Capabilities) *Capabilities {
	return &Capabilities{
		Model:            c.GetModel(),
		ModelRevision:    c.GetModelRevision(),
		CodeRevision:     c.GetCodeRevision(),
		Formats:          append([]string(nil), c.GetFormats()...),
		MaxModelBytes:    c.GetMaxModelBytes(),
		MaxVertices:      c.GetMaxVertices(),
		MaxTriangles:     c.GetMaxTriangles(),
		SamplingDefaults: samplingDefaultsFromProto(c.GetSamplingDefaults()),
		MaxBeams:         int(c.GetMaxBeams()),
		Postprocess:      c.GetPostprocess(),
		MaxInfluences:    int(c.GetMaxInfluences()),
	}
}
