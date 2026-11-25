# Self-hosted image models with the painter package

The painter service has three backends: Google, OpenAI, and **comfy**. The
comfy backend runs open-weight image models on our own GPU, behind
rootpuller-api. You send a prompt, optional reference images and a few
options. You never see the ComfyUI behind it: there are no workflows, node IDs
or file names in the API.

You need `github.com/entwico/rootpuller-sdk` v0.7.0 or later and rootpuller-api
v3.4.0 or later; `RefineFaces` needs the releases after SDK v0.8.0 and
rootpuller-api v3.5.0.

## Which model for what

| Model | Constant | Input | Use it for | Default size | Speed on our GPU |
|---|---|---|---|---|---|
| `qwen-image-2.1` | `painter.ComfyModelQwenImage` | text, up to 7 reference images; **edit** | putting a real product, person or logo into a new scene; combining several references; editing an existing image (change the text on a sign, swap an object, change the season) | 1152×1536 | about 30 s at 768×1024 (40 steps); full size takes longer |
| `minimax-h3-image` | `painter.ComfyModelMiniMaxH3Image` | text, up to 16 reference images (`<Picture 1>`, `<Picture 2>`, …); **edit** | the most photographic results: people, products and places that should look shot, not generated; edits that keep a person and change the scene | 1728×2304 (about 4 MP; sizes in multiples of 32, up to 3072) | about 30 s for text-to-image and about 70 s for an edit at full size on the test GPU (6 steps) |
| `moss-image` | `painter.ComfyModelMOSSImage` | text only | photorealistic scenes from a description, especially with **readable text** in the picture: menus, signs, labels, posters | 1152×1536 | about 2 min at full size (50 steps) |
| `krea-2-turbo` | `painter.ComfyModelKrea2Turbo` | text only | quick drafts to explore an idea or a composition before rendering it with one of the other models | 1536×1024 | the fastest of the three (8 steps) |

Rules of thumb:

- **Something that has to look like a real thing you have a picture of?** Use
  Qwen with references, or MiniMax for a more photographic result.
- **A photo that must not look generated?** Use MiniMax. It renders at about
  4 megapixels; smaller sizes look worse, not just smaller.
- **Changing an image you already have?** Use Qwen through `Edit`.
- **A small face in a bigger picture is soft or drifts from the person?** Use
  Qwen through `RefineFaces`.
- **A new picture from words only?** Use MOSS. Try Krea first if you are
  still trying out prompts.
- **Need a transparent background, a mask-based edit, or outpainting?** Use
  the Google or OpenAI backends. The comfy backend does not do these.

The timings were measured on production with one image while the GPU was
free. Jobs run one after
another on a single GPU, so a busy deployment adds waiting time (see
[Queueing and progress](#queueing-and-progress)). To try out prompts, render
small (e.g. 768×1024) and only render full size once the prompt works.

## Setup

The comfy backend uses the same client as the rest of the SDK:

```go
sdk, err := rootpullersdk.New("http://rootpuller-api:8755",
    rootpullersdk.WithTokenSource(oauth.TokenSource(ctx)),
)
if err != nil {
    return err
}

p := painter.NewService(sdk)
```

### Picking a deployment

rootpuller-api can route to several ComfyUI deployments. Each one has a name
and a list of models it serves. The production deployment is called
`cluster`, serves all three models, and is the default. You only need to pick
a deployment when there is more than one:

```go
// for every comfy call made by this service
p := painter.NewService(sdk, painter.WithComfyUIDeployment("cluster"))

// for a single call; overrides the service default
ctx = rootpullersdk.ContextWithComfyUIDeployment(ctx, "cluster")
```

Either one sets the `comfyui-deployment` gRPC header. Without it the server
uses its configured default deployment.

## Generate from text

```go
res, err := p.Generate(ctx,
    `Candid smartphone photo of a chalkboard menu leaning against the wall of a
wooden mountain hut, handwritten in white chalk: "Kaiserschmarrn 12,50" and
"Apfelstrudel 6,90". Flat overcast daylight, a bit of clutter.`,
    &painter.GenerateOptions{
        Backend: painter.GenerateComfy{
            Model:  painter.ComfyModelMOSSImage,
            Width:  rootpullersdk.Ptr(1152),
            Height: rootpullersdk.Ptr(1536),
        },
    })
if err != nil {
    return err
}

for _, img := range res.Images {
    // img.Name is "image_0.png", "image_1.png", …; img.Data holds the bytes
    _ = os.WriteFile(img.Name, img.Data, 0o644)
}
```

`GenerateComfy` options:

| Field | Meaning | Default |
|---|---|---|
| `Model` | required, one of the constants above | — |
| `NumberOfImages` | 1–4. Each image is a separate GPU job, run one after another | 1 |
| `Seed` | seed of the first image; image *i* uses `Seed + i`. A fixed seed with the same prompt and size gives the same picture again | random |
| `Width`, `Height` | multiples of 16, 256–2048 each | per model, see the table |
| `OutputFormat` | `ComfyOutputFormatPNG` or `ComfyOutputFormatJPEG` (quality 92) | PNG |

Useful sizes: portrait 1152×1536, landscape 1536×1152, square 1328×1328,
story 1088×1920.

## Generate with reference images (Qwen)

References are images the model should reproduce: a product, a logo, a
person, a room. The prompt refers to them as `<image1>`, `<image2>`, … in the
order of `References`:

```go
bottle, _ := os.Open("bottle.jpg")
label, _ := os.Open("label-closeup.png")

res, err := p.Generate(ctx,
    `Candid documentary photo of the bottle from <image1> lying in autumn
leaves on a forest floor, the label exactly as shown in <image2>. Soft
overcast light, reflections of the environment on the glass.`,
    &painter.GenerateOptions{
        Backend: painter.GenerateComfy{Model: painter.ComfyModelQwenImage},
        References: []rootpullersdk.Upload{
            {Name: "bottle.jpg", MIMEType: "image/jpeg", Content: bottle},
            {Name: "label.png", MIMEType: "image/png", Content: label},
        },
    })
```

- Up to 7 references, each at most 32 MiB, as PNG, JPEG or WebP.
- Only Qwen accepts references. With MOSS or Krea the call fails with
  `InvalidArgument`. With the Google or OpenAI backend the SDK rejects it
  locally.
- Name the references explicitly in the prompt ("the bottle from `<image1>`")
  and say what has to stay unchanged ("the label exactly as shown in
  `<image2>`"). A tight crop of the detail that matters (a label, a face, a
  logo) works better than a wide shot where that detail is small.

## Edit an existing image (Qwen)

`Edit` keeps the layout of the input image and changes what the prompt asks
for. The input image is also `<image1>` in the prompt:

```go
in, _ := os.Open("chalkboard.png")

res, err := p.Edit(ctx,
    `Change only the chalk text on the board in <image1> to "Apfelstrudel 6,90".
Keep everything else exactly the same.`,
    rootpullersdk.Upload{Name: "chalkboard.png", MIMEType: "image/png", Content: in},
    &painter.EditOptions{
        Backend: painter.EditComfy{Model: painter.ComfyModelQwenImage},
    })
```

- Only Qwen supports `Edit`. MOSS and Krea fail with `InvalidArgument`.
- The output keeps the input's size unless you set `Width` and `Height`. If you
  set them, the input is scaled and centre-cropped to that size first.
- `EditOptions.Mask` is not supported on the comfy backend. To restrict the
  change, describe it in the prompt and say what must stay the same.
- `OutpaintImage` has no comfy backend.

## Refine small faces (Qwen)

`RefineFaces` is a face detailer. Use it when a face is small in the picture,
for example the full-body panel of a character sheet, and comes out soft or
not quite like the person. For each face the server:

1. finds the face (or takes your box),
2. crops it with room for the hairline and jaw,
3. redraws the crop at about 1024 px with Qwen, matching your reference
   images,
4. moves the redrawn face onto the original's position and size,
5. blends it back through a soft round mask with matched colours.

Nothing outside that mask changes, and the output has the input's size.

```go
sheet, _ := os.Open("sheet.png")      // full body left, close-ups right
portrait, _ := os.Open("portrait.png") // the frontal close-up, cropped

res, err := p.RefineFaces(ctx, "", // the prompt is optional
    rootpullersdk.Upload{Name: "sheet.png", MIMEType: "image/png", Content: sheet},
    &painter.RefineFacesOptions{
        Backend:       painter.RefineFacesComfy{Model: painter.ComfyModelQwenImage, NumberOfImages: new(2)},
        References:    []rootpullersdk.Upload{{Name: "portrait.png", MIMEType: "image/png", Content: portrait}},
        SearchRegions: []painter.Region{{X: 0, Y: 0, Width: 1.0 / 3, Height: 1}}, // the left panel only
    })
// res.Metadata.Faces: the refined face boxes, normalised to 0–1.
```

- **References carry the identity.** Pass one to three close-ups of the same
  person. The redrawn face takes their facial structure, eye colour and small
  marks such as freckles or a nose stud. Without references the face keeps
  its own look, cleaned up.
- **The face keeps its pixel size.** A 60 px face is still 60 px wide in the
  output. What changes is that the face is clean, consistent with the
  references and free of mush. Detail finer than a pixel (single eyelashes)
  cannot appear at that size.
- **Detection** finds upright faces from about 24 px (`MinFaceSize`, at least 16), largest
  first, at most 4 (`MaxFaces`, max 8). It misses strong profiles. For those,
  pass `FaceBoxes` with the face's box. Detection is then skipped.
- **No face found** fails with `FailedPrecondition`. You never get an
  unchanged image back by accident.
- **Variants** (`NumberOfImages`, 1–4) refine the same faces with seed + i and
  differ only in the faces. The seeds come back in `ImageMetadata.Seed`.
- **`Denoise`** defaults to 1, a full redraw guided by the crop. Lower values
  start from the crop itself and keep its blur, so they rarely help.
- **Time:** about a minute per face per image on our GPU, plus queue time.
- **Inputs** are limited to 16 megapixels (e.g. 4096×4096).
- **PNG output** keeps every pixel outside the faces bit-identical for 8-bit
  inputs, translucent ones included; alpha is never changed. A 16-bit input
  comes back as 8-bit. JPEG re-encodes the
  whole image.

## Negative prompt and guidance

`GuidanceScale` (1–10) sets classifier-free guidance: how strongly sampling
follows the prompt. `NegativePrompt` names what the picture must not show, and
the model reads it only while guidance is above 1.

```go
res, err := p.Edit(ctx, prompt, sheet, &painter.EditOptions{
    Backend: painter.EditComfy{
        Model:          painter.ComfyModelQwenImage,
        GuidanceScale:  new(2.5),
        NegativePrompt: "text, lettering, logo, duplicate camera, visible screen content, glossy skin, airbrushed",
    },
})
```

| Model | Default guidance | Negative prompt |
|---|---|---|
| `qwen-image-2.1` | 1: fastest, but the negative prompt is never read | needs `GuidanceScale` above 1 |
| `moss-image` | 3 | works as is |
| `krea-2-turbo` | none: distilled to sample without it | rejected, and so is `GuidanceScale` |
| `minimax-h3-image` | none: distilled to sample without it | rejected, and so is `GuidanceScale` |

On Qwen, guidance above 1 is the bigger step toward a photo that does not
look generated: the subject follows the prompt more closely (a pose, an
object that has to be there), and skin keeps its texture instead of turning
glossy. The negative prompt then removes specific failures; in our tests,
`text, lettering, logo` removed the invented lettering on a camera that a
guided render without it still had. Start at 2.5 and compare a few seeds
before going higher.

- Keep the negative prompt short and targeted: a few terms per failure you
  actually see, not a long generic list. The server takes at most 2000
  characters.
- Guidance above 1 runs the model twice per step, so the sampling takes about
  twice as long. On our test GPU a Qwen image at 768×1024 took 32 s at
  guidance 1 and 57 s at 2.5 or 4.
- A negative prompt with guidance 1, either set or the Qwen default, fails
  with `InvalidArgument`: it would otherwise be ignored without a word.

## Queueing and progress

A ComfyUI deployment runs one job at a time. Jobs from all callers wait in its
queue. The call stays open while it waits, with no time limit on the wait
itself, and reports what is happening through `OnProgress`:

```go
opts := &painter.GenerateOptions{
    Backend: painter.GenerateComfy{Model: painter.ComfyModelMOSSImage},
    OnProgress: func(pr painter.Progress) {
        log.Debug("painter progress", "stage", pr.Stage, "pct", pr.Percentage, "msg", pr.Message)
    },
}
```

| Stage | Message, for example |
|---|---|
| `StageQueued` | `queued: 2 job(s) ahead` (repeated while waiting); on a Runpod deployment `queued: waiting for a runpod worker`, which includes the worker's start |
| `StageGenerating` | `generating image 1 of 2: step 17/50` |
| `StageUploading` | the images are being sent back to you |

`Percentage` goes from 0 to 1 and never decreases. With several images it
covers all of them.

**Timeouts and cancelling.** Set the deadline on your `ctx` to how long you
are willing to wait, including the queue. Cancelling the context, or reaching
its deadline, removes your jobs from the queue or stops the one that is
running, so an abandoned call does not keep the GPU busy. Independently of
your deadline, the server gives up after 20 minutes per image and returns
`Unavailable`.

## What comes back

`Result.Images` holds the files in order (`image_0.png`, `image_1.png`, …).
`Result.Metadata` holds:

- `Backend` is `"comfy"`, and `Model` is the model you asked for.
- `Images[i].Seed` is the seed actually used. Keep it if you want to render the
  same picture again, for example at a larger size.
- `Images[i].Size` is the output size.
- `Notes` contains `deployment: <name>`, which tells you where the job ran.
- `ProcessingTime` is the wall time including the queue.
- `Usage` is empty on a deployment with a GPU of our own, such as `cluster`.
  On a deployment that rents GPU time by the second (Runpod), it carries the
  estimated cost of the call: `Usage.EstimatedCost()` returns, for example,
  `(0.05, "USD")`. That is the time the job ran times the GPU price; a
  worker's start and its idle time afterwards are billed too, but belong to no
  single call. Tokens are always zero.

The images are re-encoded by rootpuller-api before they reach you. ComfyUI
writes its whole workflow into the PNG metadata, and that is removed. PNG
output is lossless, so the pixels are exactly what the model produced.

There is no safety filter on the comfy backend. `SafetyBlocked` is always
false, so a call never comes back with a blocked image.

## Errors

| Code | When |
|---|---|
| `InvalidArgument` | missing `Model`; a `NegativePrompt` without guidance above 1 or longer than 2000 characters, or `NegativePrompt` / `GuidanceScale` with Krea or MiniMax; `GuidanceScale` outside 1–10; references with a text-only model, more than 7 with Qwen or more than 16 with MiniMax; `Edit` with MOSS or Krea; `RefineFaces` with anything but Qwen; more than 3 `RefineFaces` references; regions outside 0–1; a mask with `EditComfy`; a size that is not a multiple of 16 or outside 256–2048 (MiniMax: a multiple of 32, up to 3072); `NumberOfImages` outside 1–4; an input that is not a PNG, JPEG or WebP image |
| `FailedPrecondition` | `RefineFaces` found no face (try `FaceBoxes`, a lower `MinFaceSize`, or wider `SearchRegions`) |
| `NotFound` | the deployment named in the header is not configured, or that deployment does not serve the model. The message lists the models it does serve |
| `Unavailable` | the comfy backend is not configured on this rootpuller-api, the deployment cannot be reached, or a job ran longer than 20 minutes per image |
| `Canceled`, `DeadlineExceeded` | your context ended. The jobs were removed from the deployment |

## Testing your code

`rootpullertest` fakes the painter service. `GenerateRequestFunc` gives you the
decoded request, including the reference images in order and the
`comfyui-deployment` header, so you can assert on them without a GPU; it
also carries `NegativePrompt` and `GuidanceScale`, which `EditRequestFunc`
reports for `Edit` too. The fake applies the server's rules for those two.
`RefineFacesFunc` does the same for `RefineFaces`, and `Metadata.Faces` sets
the face boxes the fake reports.

## Trying it in the showroom

The showroom (Painter → Generate image / Edit image) has the comfy backend
with templates for each model: `comfy moss chalkboard`, `comfy qwen
references`, `comfy krea draft`, and `comfy qwen translate` for edit. The
Routing menu has an `X-ComfyUI-Deployment` header for picking a deployment.
Each request's JSON and curl view show what the SDK sends.
