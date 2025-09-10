# HTTP continuous streaming

MediaMTX can expose live streams over plain HTTP as a continuous byte stream, using either MPEG-TS or FLV containers. This is useful for simple players, embedded devices, or browser playback with HTTP-FLV libraries.

## Enable

Edit `mediamtx.yml` and enable the HTTP continuous stream server:

```yml
# Global settings -> HTTP continuous stream server
httpContinuousStream: yes
httpContinuousStreamAddress: :8891
# optional TLS
httpContinuousStreamEncryption: no
httpContinuousStreamServerKey: server.key
httpContinuousStreamServerCert: server.crt
# CORS
httpContinuousStreamAllowOrigin: "*"
# trusted reverse proxies (optional)
httpContinuousStreamTrustedProxies: []
# services to enable: "ts", "flv"
httpContinuousStreamServices: ["ts", "flv"]
```

## Endpoints

For a stream published to path `mystream`, endpoints are:

- TS: `http://<host>:8891/mystream.ts` or `http://<host>:8891/mystream/stream.ts`
- FLV: `http://<host>:8891/mystream.flv` or `http://<host>:8891/mystream/stream.flv`

Authentication, path matching, and query handling follow the usual rules (same as other readers). If basic auth is enabled on the path, standard HTTP Basic credentials are used.

## Players and tools

- FFplay
  - TS: `ffplay -fflags nobuffer http://localhost:8891/mystream.ts`
  - FLV: `ffplay http://localhost:8891/mystream.flv`
- VLC
  - Media → Open Network Stream → URL `http://localhost:8891/mystream.ts`
  - Or `http://localhost:8891/mystream.flv`
- FFmpeg (ingest/remux)
  - `ffmpeg -i http://localhost:8891/mystream.ts -c copy out.ts`
  - `ffmpeg -i http://localhost:8891/mystream.flv -c copy out.flv`
- Browser (HTTP-FLV via flv.js)
  - Minimal example:

```html
<!DOCTYPE html>
<html>
  <head>
    <meta charset="utf-8" />
    <script src="https://cdn.jsdelivr.net/npm/flv.js@latest/dist/flv.min.js"></script>
  </head>
  <body>
    <video id="video" controls autoplay muted style="width: 640px;"></video>
    <script>
      if (flvjs.isSupported()) {
        const player = flvjs.createPlayer({
          type: "flv",
          url: "http://localhost:8891/mystream.flv",
          isLive: true,
          hasAudio: true,
          hasVideo: true,
        });
        player.attachMediaElement(document.getElementById("video"));
        player.load();
        player.play();
      }
    </script>
  </body>
</html>
```

## Notes

- Services gating: only services listed in `httpContinuousStreamServices` are exposed; unsupported endpoints return 404.
- CORS: allowed origin can be set with `httpContinuousStreamAllowOrigin`.
- TLS: set `httpContinuousStreamEncryption: yes` and provide `httpContinuousStreamServerKey`/`httpContinuousStreamServerCert`.
- Reverse proxies: when placed behind a proxy, configure `httpContinuousStreamTrustedProxies` to ensure correct client IP handling.
- Paths: both `/<path>.ts|.flv` and `/<path>/stream.ts|stream.flv` are supported.
