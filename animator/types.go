package animator

import (
	"time"

	rootpullersdk "github.com/entwico/rootpuller-sdk"
	animatorpb "github.com/entwico/rootpuller-sdk/internal/gen/proto/com/entwico/rootpuller/animator"
)

// Motion is one description to animate.
type Motion struct {
	// Prompt says what the model does, in plain English. The motion model
	// was trained on captions that start with "An object", e.g. "An object
	// walks forward.".
	Prompt string

	// Name is the clip's name in the result. Empty: clip_<index>. Letters,
	// digits, '_' and '-' only. With more than one take the clips are
	// <name>_<take>.
	Name string
}

// Facing names two joints that tell the model which way the skeleton looks.
type Facing struct {
	// Right and Left are a pair side by side, right first (e.g. the two
	// thighs); or, with BodyAxis, a pair along the body, head end first.
	Right    string
	Left     string
	BodyAxis bool
}

func (f *Facing) toProto() *animatorpb.Facing {
	if f == nil {
		return nil
	}

	return &animatorpb.Facing{Right: f.Right, Left: f.Left, BodyAxis: f.BodyAxis}
}

func facingFromProto(f *animatorpb.Facing) Facing {
	return Facing{Right: f.GetRight(), Left: f.GetLeft(), BodyAxis: f.GetBodyAxis()}
}

// Stage names one phase of an animation task.
type Stage string

const (
	StageUnspecified Stage = ""
	StageQueued      Stage = "queued"
	StageLoading     Stage = "loading"
	StagePreparing   Stage = "preparing"
	StageGenerating  Stage = "generating"
	StageExporting   Stage = "exporting"
)

var stageFromProto = map[animatorpb.AnimateProgress_Stage]Stage{
	animatorpb.AnimateProgress_STAGE_UNSPECIFIED: StageUnspecified,
	animatorpb.AnimateProgress_STAGE_QUEUED:      StageQueued,
	animatorpb.AnimateProgress_STAGE_LOADING:     StageLoading,
	animatorpb.AnimateProgress_STAGE_PREPARING:   StagePreparing,
	animatorpb.AnimateProgress_STAGE_GENERATING:  StageGenerating,
	animatorpb.AnimateProgress_STAGE_EXPORTING:   StageExporting,
}

// Progress is one periodic update from a running task. While generating,
// Completed of Total counts clips; other stages leave both zero.
type Progress struct {
	Stage     Stage
	Completed int64
	Total     int64
	// QueuePosition is how many tasks run or wait ahead of this one.
	QueuePosition int
}

func progressFromProto(p *animatorpb.AnimateProgress) Progress {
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

// Options tunes AnimateModel. Motions is required; everything else has a
// server default.
type Options struct {
	// Motions are the descriptions to animate, 1 to Capabilities.MaxMotions.
	Motions []Motion

	// Takes is how many clips are generated per motion, each with its own
	// seed. Results vary, so several takes give something to choose from.
	// Nil: 1.
	Takes *int

	// Guidance is how strongly a clip follows its prompt. Nil keeps
	// Capabilities.DefaultGuidance.
	Guidance *float64

	// Seed is the seed of the first take; take n uses Seed + n. Nil: the
	// server picks one and reports it in Animation.Seed.
	Seed *int64

	// Labels gives joints their anatomical label ("Hips", "Left Thigh",
	// "Tail"), by joint name. The server labels joints that already carry
	// such names; joints named bone_0 .. bone_N need labels from the caller.
	Labels map[string]string

	// Facing is the pair of joints that fixes the skeleton's forward
	// direction. Nil: chosen by the server from the labels, or none.
	Facing *Facing

	// OnProgress is called for every progress frame, on the consuming
	// goroutine.
	OnProgress func(Progress)
}

func (o *Options) toProto() *animatorpb.AnimateOptions {
	motions := make([]*animatorpb.Motion, 0, len(o.Motions))
	for _, m := range o.Motions {
		motions = append(motions, &animatorpb.Motion{Prompt: m.Prompt, Name: m.Name})
	}

	var takes *int32

	if o.Takes != nil {
		v := int32(*o.Takes) //nolint:gosec // take counts fit int32
		takes = &v
	}

	return &animatorpb.AnimateOptions{
		Motions:  motions,
		Takes:    takes,
		Guidance: o.Guidance,
		Seed:     o.Seed,
		Labels:   o.Labels,
		Facing:   o.Facing.toProto(),
	}
}

// Joint is one joint of the uploaded skeleton, as the motion model saw it.
type Joint struct {
	Name string
	// Parent is the index of the parent joint in Animation.Joints; -1 for
	// the root.
	Parent int
	// Label is the anatomical label that was used.
	Label string
	// Unlabelled reports a label that is a guess or a placeholder; give the
	// joint one in Options.Labels.
	Unlabelled bool
	// X, Y, Z are the rest position in the uploaded model's space, Y up.
	X float64
	Y float64
	Z float64
}

// Clip is one animation in the result.
type Clip struct {
	// Name is the animation's name in the model file.
	Name   string
	Prompt string
	// Seed reproduces this clip together with its prompt.
	Seed   int64
	Frames int
}

// Animation is an animated model: its clips, the skeleton as it was read, and
// the file.
type Animation struct {
	// Seed is the seed of the first take.
	Seed     int64
	Guidance float64

	// Clips in generation order: every motion's takes, motion by motion.
	Clips []Clip
	// FPS is the frame rate of every clip.
	FPS int

	// Joints in hierarchy order: a parent comes before its children.
	Joints []Joint
	// Facing is the pair that was used; empty names when there was none.
	Facing Facing

	// Notes say what to know about the result: unlabelled joints, a missing
	// facing pair, motion the model cannot reproduce.
	Notes []string

	ProcessingTime time.Duration

	// Model is the animated model as a binary glTF ("animated.glb",
	// model/gltf-binary) holding one animation per clip. It is rebuilt in the
	// motion model's own frame: rest pose, orientation and scale differ from
	// the upload, so the clips belong to this file.
	Model rootpullersdk.File
}

func animationFromProto(m *animatorpb.AnimateMetadata) *Animation {
	clips := make([]Clip, 0, len(m.GetClips()))
	for _, c := range m.GetClips() {
		clips = append(clips, Clip{Name: c.GetName(), Prompt: c.GetPrompt(), Seed: c.GetSeed(), Frames: int(c.GetFrames())})
	}

	joints := make([]Joint, 0, len(m.GetJoints()))
	for _, j := range m.GetJoints() {
		joints = append(joints, Joint{
			Name:       j.GetName(),
			Parent:     int(j.GetParent()),
			Label:      j.GetLabel(),
			Unlabelled: j.GetUnlabelled(),
			X:          j.GetX(),
			Y:          j.GetY(),
			Z:          j.GetZ(),
		})
	}

	return &Animation{
		Seed:           m.GetSeed(),
		Guidance:       m.GetGuidance(),
		Clips:          clips,
		FPS:            int(m.GetFps()),
		Joints:         joints,
		Facing:         facingFromProto(m.GetFacing()),
		Notes:          append([]string(nil), m.GetNotes()...),
		ProcessingTime: time.Duration(m.GetProcessingTimeMs()) * time.Millisecond,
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
	MinJoints     int
	MaxJoints     int

	MaxMotions int
	MaxTakes   int
	// MaxClips caps motions × takes of one call.
	MaxClips       int
	MaxPromptChars int

	DefaultGuidance float64
	MinGuidance     float64
	MaxGuidance     float64

	// ClipFrames and FPS are every clip's length and rate.
	ClipFrames int
	FPS        int
}

func capabilitiesFromProto(c *animatorpb.Capabilities) *Capabilities {
	return &Capabilities{
		Model:           c.GetModel(),
		ModelRevision:   c.GetModelRevision(),
		CodeRevision:    c.GetCodeRevision(),
		Formats:         append([]string(nil), c.GetFormats()...),
		MaxModelBytes:   c.GetMaxModelBytes(),
		MinJoints:       int(c.GetMinJoints()),
		MaxJoints:       int(c.GetMaxJoints()),
		MaxMotions:      int(c.GetMaxMotions()),
		MaxTakes:        int(c.GetMaxTakes()),
		MaxClips:        int(c.GetMaxClips()),
		MaxPromptChars:  int(c.GetMaxPromptChars()),
		DefaultGuidance: c.GetDefaultGuidance(),
		MinGuidance:     c.GetMinGuidance(),
		MaxGuidance:     c.GetMaxGuidance(),
		ClipFrames:      int(c.GetClipFrames()),
		FPS:             int(c.GetFps()),
	}
}
