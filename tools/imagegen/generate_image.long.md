generate_image — generate a new raster image from a prompt, or edit/reference
existing images. Synchronous: it returns when the files are on disk.

## When to call it

Call it when the user wants a picture produced: illustration, photograph-style
render, texture, icon, poster, concept art, or a variation of an image they
already have. Call it once per intent, not once per parameter you are unsure
about — read the error, then call again if it is worth another attempt.

Do not call it when an exact drawing is wanted (charts, diagrams, plots, UI
mockups): those belong in code or Markdown, where the user can correct a number.
Never present a drawn SVG or CSS shape as generated artwork.

## Parameters

- `prompt` (required) — the brief. Subject, setting, medium, composition, lighting,
  style, and any text that must appear verbatim in quotes. State what must not
  appear; negation works better than "no".
- `images` — existing images to edit or reference: project-relative or absolute
  paths, `http(s)` URLs, or `data:` URLs, in order. Non-empty `images` means an
  edit/reference call.
- `path` — where to save. Relative paths resolve under the project. The extension
  is replaced with the format the provider actually returned; with `n>1`, `-1`,
  `-2` … is appended per file. Omit it for `<output_dir>/image_<id>`.
- `model` — only the models listed in the schema enum. Omit unless the request
  needs a specific one; the default is the user's first allowed model.
- `aspect` / `resolution` — the portable shape vocabulary (`1:1`, `16:9`, … and
  `0.5K` … `4K`). Providers that speak neither get these lowered onto a pixel size.
- `size` — exact `WIDTHxHEIGHT` for hosts that require pixels. Never combined with
  `aspect`/`resolution`: they are two answers to one question.
- `output_format` — `png`, `jpeg` or `webp` when the provider offers a choice.
  `png` is the safe default; `jpeg` is smaller for photographic output.
- `background` — `transparent` for cutouts, `opaque` for photographs. Honour what
  the result reports: if the provider ignored it, do not claim otherwise.
- `n` — how many images. Each is a separate file and a separate charge. Providers
  that cannot return more than one reject `n>1` before anything is spent.

## Provider differences you must not paper over

- The schema is already filtered to your allowed models: an option no allowed model
  accepts is omitted, and each option's description names the models that accept
  and refuse it. Trust those markings over guessing.
- Shape: some models take `aspect`, some take pixels, some take neither and use
  their own default. The tool lowers `aspect`/`resolution` to a pixel size where it
  can, and reports `unsupported_option` naming the accepted values where it
  cannot.
- Transparency: only some models honour `background: transparent`.
- Format: `output_format` is refused for models that always return PNG.
- Text rendering: short quoted strings render far more reliably than paragraphs.

## Reading the result

The result lists every saved path, the dimensions when the provider reported them,
the byte size, the model used, and the cost when known. If the images are attached
above, look at them — that is free. Otherwise call `read` with
`include_image: true` on a listed path if you need to verify the content.

## Failures

The tool is at-most-once: nothing is retried automatically, because a retried
image request is billed twice. Read the error type:

- `invalid_input` / `unsupported_option` / `model_not_allowed` — fix the argument
  and call again. Nothing was spent.
- `auth` / `insufficient_quota` — the credential or the plan is the problem.
  The tool already tried the next allowed model before returning this; when it
  still fails, tell the user, do not loop.
- `content_policy` — reword the prompt once at most.
- `rate_limit` — wait, then call again.
- `file_exists` — the destination exists and `overwrite` is `ask` or `never`. The
  generated image is not lost: the error names a temp copy (with the intended
  path beside it); copy it to the intended path if you still want it there, or
  pass a different path.
- `no_image` — the provider answered without an image; try a plainer prompt or a
  different allowed model.
- `server` / `network` — the request may or may not have been billed. Call again
  only if another attempt is wanted.

Preserve watermarks, signatures and credit labels that appear in input images; do
not ask for them to be removed.
