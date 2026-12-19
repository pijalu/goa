generate_image — create or edit a raster image, saved as a file.

Use when the user asks for a picture: an illustration, a photo, a diagram-as-image,
an icon, a texture, a poster. One file is written per image and the paths come back
in the result.

Do not use it for charts or anything a plot library, SVG or CSS can draw exactly —
those must stay text or code the user can edit. Do not use it to "show" a file that
already exists: pass it to read with include_image instead.

Prompt like a brief: subject · setting · medium · composition · light · any text
verbatim in quotes · what must NOT appear. For an edit, say what to keep as clearly
as what to change.

Every image is billed, so ask for n>1 only when the user asked for variants.
If saving is refused because the file exists, the error names a temp copy you
can move into place instead of regenerating.
