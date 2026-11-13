# Images

A path in a prompt is ordinary text, not an attachment. When the pixels matter —
a screenshot, a diagram, an error dialog — ask the model to read the path and it
calls `read` on it. PNG and JPEG are supported; the tool recognizes them by their
bytes, so a misleading or missing extension does not matter. The result carries
the picture itself to the model, plus one line naming the format, source
and transmitted dimensions, and whether its EXIF orientation was corrected. When
the two sets of dimensions differ, the transmitted picture was scaled to fit.

```text
Explain the error in this screenshot:
"$HOME/Library/Application Support/com.raycast.macos/clipboard/example.png"
```

The line goes to the model only: tau does not print it, so a successful image
read stays as quiet as any other read. Spaces or non-ASCII characters in the
path are fine.

Limits, enforced locally before anything is sent:

| Limit | Value |
| --- | --- |
| Source file | 8 MiB, the same cap as any other read |
| Source image | positive dimensions, ≤ 8192 px per side, ≤ 25,000,000 pixels |
| Transmitted image | longest edge ≤ 2048 px, aspect ratio kept, never upscaled |
| Encoded image | ≤ 8 MiB after re-encoding |
| Session images | ≤ 16 occurrences and ≤ 16 MiB of encoded payloads |
| Serialized request | ≤ 40 MiB of JSON, including base64 expansion |

Every image is re-encoded, even when it needs no resizing: PNG stays PNG with
alpha preserved, JPEG is re-encoded at quality 90. EXIF, GPS, thumbnails,
comments and other source metadata are dropped; colour-profile fidelity is not
guaranteed, so do not rely on exact colour for colour-critical work. An
oversized source must be reduced outside tau first, and animated PNG is rejected
rather than silently reduced to its first frame. An image cannot be paged:
supplying `offset` or `limit` to an image read is an error.

Payloads live only in the conversation and in the requests in flight. A session
records the read's own result text — the format, dimensions and source path — and
nothing else about the image, so a resume carries that text without the pixels
instead of silently replaying a path whose contents may have changed.

A read that would push the session over its image limits fails with an
explanatory result, and the model continues without it. Start a new
conversation with `/new`, or read fewer or smaller images.

Supported configuration: the default `deepseek-flash` model and the default
`https://api.deepseek.com` endpoint, verified against tool-role image parts and
streaming. Other models or endpoints are not claimed
to accept images; a rejection is reported as a failure with the provider's
category rather than shown as a text-only success. Because the request body can
echo image data, provider error text is withheld for image-bearing requests.

The [sandbox](sandbox.md) does not restrict reads, so a path anywhere you can
read works, the Raycast clipboard path above included. The one exception is the
launch directory under `--no-cwd`, whose contents are hidden.
