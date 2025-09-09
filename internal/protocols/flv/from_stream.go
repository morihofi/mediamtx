package flv

import (
    "bufio"
    "errors"
    "io"
    "time"

    "github.com/bluenviron/gortsplib/v4/pkg/format"
    "github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"

    "github.com/bluenviron/mediamtx/internal/logger"
    "github.com/bluenviron/mediamtx/internal/protocols/rtmp/h264conf"
    "github.com/bluenviron/mediamtx/internal/stream"
    "github.com/bluenviron/mediamtx/internal/unit"
)

var errNoSupportedCodecs = errors.New("no supported codecs")

// deadlineSetter abstracts SetWriteDeadline for different transports.
type deadlineSetter interface {
    SetWriteDeadline(time.Time) error
}

type writer struct {
    bw *bufio.Writer
    // header flags
    hasAudio bool
    hasVideo bool
    // timing
    ds           deadlineSetter
    writeTimeout time.Duration
}

func (w *writer) setDeadline() {
    if w.ds != nil {
        _ = w.ds.SetWriteDeadline(time.Now().Add(w.writeTimeout))
    }
}

func (w *writer) writeHeader() (err error) {
    defer func() {
        if r := recover(); r != nil {
            err = io.ErrClosedPipe
        }
    }()
    w.setDeadline()
    // FLV header: signature, version, flags, header size
    flags := byte(0)
    if w.hasAudio {
        flags |= 0x01
    }
    if w.hasVideo {
        flags |= 0x04
    }
    header := []byte{'F', 'L', 'V', 0x01, flags, 0x00, 0x00, 0x00, 0x09}
    if _, err = w.bw.Write(header); err != nil {
        return err
    }
    // PreviousTagSize0
    if _, err = w.bw.Write([]byte{0x00, 0x00, 0x00, 0x00}); err != nil {
        return err
    }
    return w.bw.Flush()
}

func (w *writer) writeTag(tagType byte, ts uint32, payload []byte) (err error) {
    defer func() {
        if r := recover(); r != nil {
            err = io.ErrClosedPipe
        }
    }()
    w.setDeadline()
    dataSize := len(payload)
    header := make([]byte, 11)
    header[0] = tagType
    header[1] = byte(dataSize >> 16)
    header[2] = byte(dataSize >> 8)
    header[3] = byte(dataSize)
    header[4] = byte(ts >> 16)
    header[5] = byte(ts >> 8)
    header[6] = byte(ts)
    header[7] = byte(ts >> 24) // extended timestamp
    // streamID always 0
    header[8] = 0
    header[9] = 0
    header[10] = 0
    if _, err = w.bw.Write(header); err != nil {
        return err
    }
    if _, err = w.bw.Write(payload); err != nil {
        return err
    }
    // previous tag size includes header + payload
    pts := uint32(11 + dataSize)
    if _, err = w.bw.Write([]byte{byte(pts >> 24), byte(pts >> 16), byte(pts >> 8), byte(pts)}); err != nil {
        return err
    }
    return w.bw.Flush()
}

func toMs(pts int64, clock int64) uint32 {
    if clock == 0 {
        return 0
    }
    if pts < 0 {
        return 0
    }
    return uint32((pts * 1000) / clock)
}

func compTimeMs(pts, dts int64, clock int64) int32 {
    diff := (pts - dts) * 1000 / clock
    return int32(diff)
}

// FromStream maps a MediaMTX stream to a FLV writer.
func FromStream(
    strea *stream.Stream,
    reader stream.Reader,
    bw *bufio.Writer,
    ds deadlineSetter,
    writeTimeout time.Duration,
) error {
    w := &writer{bw: bw, ds: ds, writeTimeout: writeTimeout}

    setuppedFormats := make(map[format.Format]struct{})

    // detect available tracks
    var videoH264 *format.H264
    var audioAAC *format.MPEG4Audio
    var audioMP3 *format.MPEG1Audio

    for _, media := range strea.Desc.Medias {
        for _, forma := range media.Formats {
            switch f := forma.(type) {
            case *format.H264:
                if videoH264 == nil {
                    videoH264 = f
                }
            case *format.MPEG4Audio:
                if audioAAC == nil {
                    audioAAC = f
                }
            case *format.MPEG1Audio:
                if audioMP3 == nil {
                    audioMP3 = f
                }
            }
        }
    }

    if videoH264 == nil && audioAAC == nil && audioMP3 == nil {
        return errNoSupportedCodecs
    }

    w.hasVideo = videoH264 != nil
    w.hasAudio = audioAAC != nil || audioMP3 != nil
    if err := w.writeHeader(); err != nil {
        return err
    }

    // sequence headers
    if videoH264 != nil {
        if sps, pps := videoH264.SafeParams(); sps != nil && pps != nil {
            confbuf, _ := h264conf.Conf{SPS: sps, PPS: pps}.Marshal()
            // Video tag payload: FrameType+CodecID, AVCPacketType(0), CompositionTime(0), data
            payload := make([]byte, 5+len(confbuf))
            // FrameType=1 (keyframe), CodecID=7 (AVC)
            payload[0] = (1 << 4) | 7
            payload[1] = 0 // AVC sequence header
            // CompositionTime 0
            payload[2], payload[3], payload[4] = 0, 0, 0
            copy(payload[5:], confbuf)
            if err := w.writeTag(0x09, 0, payload); err != nil {
                return err
            }
        }
    }
    if audioAAC != nil {
        if audioAAC.Config != nil {
            asc, err := audioAAC.Config.Marshal()
            if err != nil {
                return err
            }
            // Audio tag header: SoundFormat(10=AAC), SoundRate(3=44k), Size(1=16bit), Type(1=stereo)
            hdr := byte(10<<4 | 3<<2 | 1<<1 | 1)
            payload := make([]byte, 2+len(asc))
            payload[0] = hdr
            payload[1] = 0 // AAC sequence header
            copy(payload[2:], asc)
            if err := w.writeTag(0x08, 0, payload); err != nil {
                return err
            }
        }
    }

    // add readers and write data
    for _, media := range strea.Desc.Medias {
        for _, forma := range media.Formats {
            clockRate := forma.ClockRate()
            switch forma := forma.(type) {
            case *format.H264:
                if videoH264 == nil || setuppedFormats[forma] != (struct{}{}) {
                }
                // create DTS extractor
                var dtsExtractor *h264.DTSExtractor
                setuppedFormats[forma] = struct{}{}
                strea.AddReader(reader, media, forma, func(u unit.Unit) error {
                    tunit := u.(*unit.H264)
                    if tunit.AU == nil {
                        return nil
                    }
                    idr := h264.IsRandomAccess(tunit.AU)
                    if dtsExtractor == nil {
                        if !idr {
                            return nil
                        }
                        dtsExtractor = &h264.DTSExtractor{}
                        dtsExtractor.Initialize()
                    }

                    dts, err := dtsExtractor.Extract(tunit.AU, tunit.PTS)
                    if err != nil {
                        return err
                    }
                    avcc, err := h264.AVCC(tunit.AU).Marshal()
                    if err != nil {
                        return err
                    }
                    // FrameType: 1 keyframe, 2 inter
                    frameType := byte(2)
                    if idr {
                        frameType = 1
                    }
                    ctime := compTimeMs(tunit.PTS, dts, int64(clockRate))
                    payload := make([]byte, 5+len(avcc))
                    payload[0] = (frameType << 4) | 7 // AVC
                    payload[1] = 1                     // AVC NALU
                    // CompositionTime 24-bit signed
                    payload[2] = byte(uint32(ctime) >> 16)
                    payload[3] = byte(uint32(ctime) >> 8)
                    payload[4] = byte(uint32(ctime))
                    copy(payload[5:], avcc)
                    ts := toMs(dts, int64(clockRate))
                    return w.writeTag(0x09, ts, payload)
                })

            case *format.MPEG4Audio:
                if audioAAC == nil {
                    continue
                }
                setuppedFormats[forma] = struct{}{}
                strea.AddReader(reader, media, forma, func(u unit.Unit) error {
                    tunit := u.(*unit.MPEG4Audio)
                    if tunit.AUs == nil {
                        return nil
                    }
                    // SoundFormat AAC(10), rate 44k, 16-bit, stereo
                    hdr := byte(10<<4 | 3<<2 | 1<<1 | 1)
                    ts := toMs(tunit.PTS, int64(clockRate))
                    for _, au := range tunit.AUs {
                        payload := make([]byte, 2+len(au))
                        payload[0] = hdr
                        payload[1] = 1 // AAC raw
                        copy(payload[2:], au)
                        if err := w.writeTag(0x08, ts, payload); err != nil {
                            return err
                        }
                    }
                    return nil
                })

            case *format.MPEG1Audio:
                if audioMP3 == nil {
                    continue
                }
                setuppedFormats[forma] = struct{}{}
                strea.AddReader(reader, media, forma, func(u unit.Unit) error {
                    tunit := u.(*unit.MPEG1Audio)
                    if tunit.Frames == nil {
                        return nil
                    }
                    // Map sample rate to FLV code
                    rateCode := byte(3) // default 44k
                    if len(tunit.Frames) > 0 {
                        // try to inspect first frame header
                        // not available here; set 44k by default
                        rateCode = 3
                    }
                    // SoundFormat=2 (MP3), size 16-bit, type stereo if possible
                    hdr := byte(2<<4 | rateCode<<2 | 1<<1 | 1)
                    ts := toMs(tunit.PTS, int64(clockRate))
                    for _, frame := range tunit.Frames {
                        payload := make([]byte, 1+len(frame))
                        payload[0] = hdr
                        copy(payload[1:], frame)
                        if err := w.writeTag(0x08, ts, payload); err != nil {
                            return err
                        }
                    }
                    return nil
                })
            }
        }
    }

    // warn about skipped formats
    n := 1
    for _, medi := range strea.Desc.Medias {
        for _, forma := range medi.Formats {
            if _, ok := setuppedFormats[forma]; !ok {
                reader.Log(logger.Warn, "skipping track %d (%s)", n, forma.Codec())
            }
            n++
        }
    }

    return nil
}
