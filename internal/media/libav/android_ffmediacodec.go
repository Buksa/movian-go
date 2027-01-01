//go:build android

package libav

/*
#include <jni.h>
#include <android/log.h>
#include <libavcodec/avcodec.h>
#include <libavcodec/jni.h>
#include <libavcodec/mediacodec.h>
#include <libavutil/hwcontext.h>
#include <libavutil/hwcontext_mediacodec.h>
#include <libavutil/opt.h>
#include <libavutil/frame.h>
#include <libavutil/buffer.h>
#include <libavutil/time.h>
#include <stdlib.h>
#include <string.h>

// copy_codec_context is defined in format.go's cgo block
// (avcodec_parameters_to_context on the stream codecpar).
extern int copy_codec_context(void *dst, void *src);

static const void *ml_ffmc_find_decoder(const char *name) {
    return (const void *)avcodec_find_decoder_by_name(name);
}

static void *ml_ffmc_alloc_ctx(const void *codec) {
    return (void *)avcodec_alloc_context3((const AVCodec *)codec);
}

// Register the JavaVM so the JNI MediaCodec backend is available
// (ndk_codec=-1 auto-selects JNI once a JVM is set; we also force it
// explicitly below because this box's libmediandk NDK shim is broken:
// missing symbols, ENOSYS replies and codec aborts).
static void ml_ffmc_set_jvm(void *vm) {
    av_jni_set_java_vm((JavaVM *)vm, NULL);
}

// Run the pts pipeline in µs: packets are sent with pts in
// AV_TIME_BASE units and pkt_timebase rescales presentationTimeUs
// back to µs on output frames. ndk_codec=0 forces the JNI backend —
// the same android.media.MediaCodec API the old wrapper used.
static void ml_ffmc_configure(void *ctx) {
    AVCodecContext *c = (AVCodecContext *)ctx;
    av_opt_set_int(c->priv_data, "ndk_codec", 0, 0);
    c->pkt_timebase = (AVRational){1, AV_TIME_BASE};
}

static int ml_ffmc_open(void *ctx, const void *codec,
                        int width, int height) {
    AVCodecContext *c = (AVCodecContext *)ctx;
    // Vendor codecs run configure() on their CodecLooper thread and
    // assert on a 0x0 MediaFormat (mid-GOP probes leave codecpar
    // without dimensions). Seed like the old JNI codec did
    // (mcp.Width/Height, 1280x720 fallback); the real size arrives
    // via the decoder's output-format reinit anyway.
    if (width <= 0)
        width = 1280;
    if (height <= 0)
        height = 720;
    if (!c->width)
        c->width = width;
    if (!c->height)
        c->height = height;
    if (!c->coded_width)
        c->coded_width = width;
    if (!c->coded_height)
        c->coded_height = height;
    return avcodec_open2(c, (const AVCodec *)codec, NULL);
}

static void ml_ffmc_free_ctx(void **ctx) {
    avcodec_free_context((AVCodecContext **)ctx);
}

static int ml_ffmc_set_extradata(void *ctx, const void *data, int size) {
    AVCodecContext *c = (AVCodecContext *)ctx;
    if (!data || size <= 0)
        return 0;
    c->extradata = av_mallocz(size + AV_INPUT_BUFFER_PADDING_SIZE);
    if (!c->extradata)
        return AVERROR(ENOMEM);
    memcpy(c->extradata, data, size);
    c->extradata_size = size;
    return 0;
}

static int ml_ffmc_has_extradata(void *ctx) {
    return ((AVCodecContext *)ctx)->extradata != NULL;
}

static void *ml_ffmc_hwdevice_alloc(void) {
    return (void *)av_hwdevice_ctx_alloc(AV_HWDEVICE_TYPE_MEDIACODEC);
}

// Store the Java Surface (global ref) in the device context and init
// it. The device does NOT own the ref (mediacodec_device_free only
// releases native_window) — the caller must DeleteGlobalRef it.
static int ml_ffmc_hwdevice_init(void *devbuf, void *surface) {
    AVBufferRef *ref = (AVBufferRef *)devbuf;
    AVHWDeviceContext *devctx = (AVHWDeviceContext *)ref->data;
    AVMediaCodecDeviceContext *mcctx =
        (AVMediaCodecDeviceContext *)devctx->hwctx;
    mcctx->surface = (jobject)surface;
    return av_hwdevice_ctx_init(ref);
}

static void *ml_ffmc_buffer_ref(void *buf) {
    return (void *)av_buffer_ref((AVBufferRef *)buf);
}

static void ml_ffmc_buffer_unref(void **buf) {
    av_buffer_unref((AVBufferRef **)buf);
}

static void ml_ffmc_set_hwdevice(void *ctx, void *buf) {
    ((AVCodecContext *)ctx)->hw_device_ctx = (AVBufferRef *)buf;
}

static void ml_ffmc_delete_global_ref(void *env, void *ref) {
    (*((JNIEnv *)env))->DeleteGlobalRef((JNIEnv *)env, (jobject)ref);
}

static void *ml_ffmc_frame_buffer(void *frame) {
    return ((AVFrame *)frame)->data[3];
}

static int64_t ml_ffmc_frame_pts(void *frame) {
    return ((AVFrame *)frame)->pts;
}

static int ml_ffmc_frame_format(void *frame) {
    return ((AVFrame *)frame)->format;
}

static int ml_ffmc_frame_width(void *frame) {
    return ((AVFrame *)frame)->width;
}

static int ml_ffmc_frame_height(void *frame) {
    return ((AVFrame *)frame)->height;
}

static int ml_ffmc_release_buffer(void *buffer, int render) {
    return av_mediacodec_release_buffer((AVMediaCodecBuffer *)buffer,
                                        render);
}


static int ml_ffmc_pixfmt_mediacodec(void) {
    return AV_PIX_FMT_MEDIACODEC;
}

// Route av_log to logcat — on Android stderr is /dev/null, without
// this FFmpeg's own diagnostics (configure failures, format parsing)
// are invisible.
static void ml_ffmc_log(void *ptr, int level, const char *fmt,
                        va_list vl) {
    if (level > av_log_get_level())
        return;
    char buf[1024];
    vsnprintf(buf, sizeof(buf), fmt, vl);
    int prio = ANDROID_LOG_DEBUG;
    if (level <= AV_LOG_ERROR)   prio = ANDROID_LOG_ERROR;
    else if (level <= AV_LOG_WARNING) prio = ANDROID_LOG_WARN;
    else if (level <= AV_LOG_INFO)    prio = ANDROID_LOG_INFO;
    __android_log_write(prio, "ffmedia", buf);
}

static void ml_ffmc_install_log(void) {
    static int once;
    if (!once) {
        once = 1;
        av_log_set_level(AV_LOG_VERBOSE);
        av_log_set_callback(ml_ffmc_log);
    }
}
*/
import "C"
import (
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	"github.com/czz/movian-go/internal/arch"
	"github.com/czz/movian-go/internal/libav"
	mediacore "github.com/czz/movian-go/internal/media/core"
	decoder "github.com/czz/movian-go/internal/video/decoder"
)

// jniEnv — attached JNIEnv for the calling OS thread
// (C: (*JVM)->GetEnv(JVM, &env, JNI_VERSION_1_6)).
func jniEnv() *C.JNIEnv { return (*C.JNIEnv)(unsafe.Pointer(arch.JNIEnv())) }

// ffmcState — per-codec state for the FFmpeg MediaCodec decoder; the
// hardware half of a lateCodec. The surface, the device context and the
// AVCodecContext in mc.Ctx exist only while the codec is open.
type ffmcState struct {
	codec      unsafe.Pointer // const AVCodec*
	params     unsafe.Pointer // AVCodecContext*, never opened: what each open copies
	fi         mediacore.FrameInfo
	mp         *mediacore.MediaPipe
	devbuf     unsafe.Pointer // AVBufferRef* — the MEDIACODEC hwdevice ctx
	surface    unsafe.Pointer // jobject — global ref, deleted in release
	frame      *libav.AVFrame // persistent receive frame
	width      int
	height     int
	h264Parser decoder.H264Parser

	// *_mediacodec video decoders REQUIRE SPS/PPS in ctx->extradata (they
	// build MediaFormat csd-0/1 at configure). MPEG-TS carries them only
	// in-band, so without extradata they are harvested from the buffers
	// before the decoder is opened.
	parameterSets
	diagN int // frames logged for diagnostics
}

// ffmcDecoderName maps AV_CODEC_ID_* to the FFmpeg *_mediacodec
// decoder name. Video only: the *_mediacodec audio decoders open on
// this box but the codec dies at the first dequeue
// (AMEDIA_ERROR_UNKNOWN) leaving silent playback — lavc audio costs
// negligible CPU and always works.
func ffmcDecoderName(id mediacore.CodecID) string {
	switch id {
	case mediacore.CodecID(C.AV_CODEC_ID_H264):
		return "h264_mediacodec"
	case mediacore.CodecID(C.AV_CODEC_ID_HEVC):
		return "hevc_mediacodec"
	case mediacore.CodecID(C.AV_CODEC_ID_MPEG4):
		return "mpeg4_mediacodec"
	case mediacore.CodecID(C.AV_CODEC_ID_MPEG2VIDEO):
		return "mpeg2_mediacodec"
	case mediacore.CodecID(C.AV_CODEC_ID_VP8):
		return "vp8_mediacodec"
	case mediacore.CodecID(C.AV_CODEC_ID_VP9):
		return "vp9_mediacodec"
	case mediacore.CodecID(C.AV_CODEC_ID_AV1):
		return "av1_mediacodec"
	}
	return ""
}

// ffmcStoreMeta — C: store_metadata (android_video_codec.c:297-314):
// pushes the buffer's meta into the reorder ring and returns the pts
// MediaCodec will hand back as presentationTimeUs.
func ffmcStoreMeta(vd *decoder.VideoDecoder, mb *mediacore.MediaBuf,
	st *ffmcState, mc *mediacore.MediaCodec, data []byte) int64 {
	mbm := &vd.Reorder[vd.ReorderPtr]
	mediacore.CopyMbmFromMb(mbm, mb)
	vd.ReorderPtr = (vd.ReorderPtr + 1) & decoder.VideoDecoderReorderMask

	isBFrame := false
	switch mc.CodecID {
	case mediacore.CodecID(C.AV_CODEC_ID_MPEG4):
		if len(data) > 4 && data[0] == 0x00 && data[1] == 0x00 &&
			data[2] == 0x01 && data[3] == 0xb6 {
			isBFrame = int(data[4])>>6 == 2
		}
	case mediacore.CodecID(C.AV_CODEC_ID_H264):
		if len(data) > 0 {
			st.h264Parser.DecodeData(data)
			isBFrame = st.h264Parser.SliceTypeNOS == decoder.SliceTypeB
		}
	}

	mbm.PTS = vd.InferPTS(mbm, isBFrame)
	return mbm.PTS
}

// ffmcFillFrameInfo — C: fill_frame_info_from_pts
// (android_video_codec.c:317-348): matches the returned pts against
// the reorder ring to recover epoch/usertime/driveclock/duration/skip.
func ffmcFillFrameInfo(fi *mediacore.FrameInfo, vd *decoder.VideoDecoder,
	st *ffmcState, mc *mediacore.MediaCodec, pts int64) (skip, matched int) {
	// DAR — same rules as LibAVDeliverFrame: frame dims scaled by the
	// frame's sample aspect ratio, falling back to the codecpar SAR.
	// MediaCodec surface buffers carry no geometry of their own, and
	// codecpar dims may still be zero when the decoder was deferred
	// — reading them from the decoded frame is the only reliable
	// source for both.
	darNum, darDen := avFrameWidth(st.frame), avFrameHeight(st.frame)
	if darNum <= 0 || darDen <= 0 {
		darNum, darDen = st.width, st.height
	}
	if darNum <= 0 || darDen <= 0 {
		darNum, darDen = 16, 9
	}
	if sarNum := avFrameSARNum(st.frame); sarNum != 0 {
		darNum *= sarNum
		darDen *= avFrameSARDen(st.frame)
	} else if mc != nil && mc.SARNum != 0 {
		darNum *= mc.SARNum
		darDen *= mc.SARDen
	}
	fi.DARNum = darNum
	fi.DARDen = darDen
	fi.PTS = pts

	for i := 0; i < decoder.VideoDecoderReorderSize; i++ {
		mbm := &vd.Reorder[i]
		if mbm.PTS == pts {
			fi.Epoch = mbm.Epoch
			fi.UserTime = mbm.UserTime
			fi.DriveClock = mbm.DriveClock
			fi.Duration = mbm.Duration
			fi.PTS = mbm.PTS
			mbm.PTS = mediacore.PTSUnset
			switch mbm.AspectOverride {
			case 1:
				fi.DARNum, fi.DARDen = 4, 3
			case 2:
				fi.DARNum, fi.DARDen = 16, 9
			}
			if mbm.Flags.Skip {
				return 1, 1
			}
			return 0, 1
		}
	}
	return 0, 0
}

// ffmcReceive — drains avcodec_receive_frame. Surface-mode frames
// (AV_PIX_FMT_MEDIACODEC) wrap a MediaCodec output buffer in
// frame->data[3]; it is released with render=1 after DeliverFrame so
// MediaCodec presents it — the 'SURF' engine only tracks the pts.
func ffmcReceive(mc *mediacore.MediaCodec, st *ffmcState,
	vd *decoder.VideoDecoder, mq *mediacore.MediaQueue) {
	for {
		ret := avcodecReceiveFrame(mc.Ctx, st.frame)
		if ret < 0 {
			break
		}

		if int(C.ml_ffmc_frame_format(st.frame.CPtr())) ==
			int(C.ml_ffmc_pixfmt_mediacodec()) {
			buffer := C.ml_ffmc_frame_buffer(st.frame.CPtr())
			pts := int64(C.ml_ffmc_frame_pts(st.frame.CPtr()))

			var fi mediacore.FrameInfo
			skip, matched := ffmcFillFrameInfo(&fi, vd, st, mc, pts)
			fi.Type = mediacore.FourCCSURF

			if st.diagN < 10 || (matched == 0 && st.diagN < 40) {
				st.diagN++
				lavTS.Debug("Video",
					"ffmc frame pts=%d match=%d epoch=%d dur=%d skip=%d",
					pts, matched, fi.Epoch, fi.Duration, skip)
			}

			if skip != 0 {
				C.ml_ffmc_release_buffer(buffer, 0)
			} else {
				// Same delivery path as every other platform:
				// the SURF engine clock-waits on fi.PTS and — for
				// pts more than ±5s off the audio clock — falls back
				// to the running gvNextpts sequence instead of
				// stalling (glw_video_android.go). The codec just
				// releases the buffer once the engine is done.
				vd.DeliverFrame(&fi)
				C.ml_ffmc_release_buffer(buffer, 1)
			}
		} else {
			// Software frame (decoder fell back to a CPU output
			// format): hand it to the regular lavc delivery path.
			pts := int64(C.ml_ffmc_frame_pts(st.frame.CPtr()))
			var mbm mediacore.MediaBufMeta
			for i := 0; i < decoder.VideoDecoderReorderSize; i++ {
				if vd.Reorder[i].PTS == pts {
					mbm = vd.Reorder[i]
					vd.Reorder[i].PTS = mediacore.PTSUnset
					break
				}
			}
			if !mbm.Flags.Skip {
				LibAVDeliverFrame(vd, vd.MP, mq, mc.Ctx, st.frame,
					&mbm, 0, mc)
			}
		}

		avFrameUnref(st.frame)
	}
}

// ffmcSend — pushes one buffer's payload into avcodec_send_packet.
func ffmcSend(mc *mediacore.MediaCodec, vd *decoder.VideoDecoder,
	st *ffmcState, mb *mediacore.MediaBuf) {
	if mb.Pkt != nil {
		pkt := mb.Pkt
		if err := DRMDecryptPacket(mc, pkt); err != nil {
			lavTS.Error("MediaCodec", "DRM decrypt failed: %s", err)
			return
		}
		// AVPacket-backed buffers carry stream-timebase pts; the
		// codec runs in µs (pkt_timebase == AV_TIME_BASE_Q).
		pts := ffmcStoreMeta(vd, mb, st, mc, nil)
		avPacketSetPTS(pkt, pts)
		avcodecSendPacket(mc.Ctx, pkt)
	} else if len(mb.Data) > 0 {
		pts := ffmcStoreMeta(vd, mb, st, mc, mb.Data)

		pkt := avPacketAlloc()
		if pkt != nil {
			defer avPacketFree(pkt)
			if avNewPacket(pkt, unsafe.Pointer(&mb.Data[0]),
				len(mb.Data)) >= 0 {
				avPacketSetPTS(pkt, pts)
				avPacketSetDTS(pkt, mb.DTS)
				avPacketSetDuration(pkt, mb.Duration)
				flags := 0
				if mb.Flags.Keyframe {
					flags |= 1 // AV_PKT_FLAG_KEY
				}
				avPacketSetFlags(pkt, flags)
				avcodecSendPacket(mc.Ctx, pkt)
			}
		}
	}
}

// open takes the video surface and opens the decoder for mb. Packets before
// the parameter sets are undecodable anyway, so it asks for more until they
// are complete (what lavf's extract_extradata does inside the probe window,
// here bounded by lateCodec).
func (st *ffmcState) open(mc *mediacore.MediaCodec, mb *mediacore.MediaBuf) (bool, error) {
	var harvested []byte
	if len(ffmcRequiredNALs(mc.CodecID)) > 0 &&
		C.ml_ffmc_has_extradata(st.params) == 0 {
		var ready bool
		if harvested, ready = st.harvest(mc.CodecID, mb.Payload()); !ready {
			return false, nil
		}
	}

	// Output surface — same 'SURF' handshake the JNI codec used:
	// MediaPipe.SetVideoCodec blocks until the Java renderer hands
	// back a Surface, returned here as a jobject.
	surface := st.mp.SetVideoCodec(mediacore.FourCCSURF, mc,
		st.mp.VideoFrameOpaque, &st.fi)
	if surface == mediacore.SurfaceWaitCancelled {
		return false, errSurfaceWaitCancelled
	}
	if surface <= 0 {
		return false, errors.New("no output surface")
	}
	// SetVideoCodec hands back a Surface that is already a global ref
	// (ml_vw_surf_job); st adopts it at once, so that every failure below
	// deletes it through release.
	st.surface = unsafe.Pointer(uintptr(surface))

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if jniEnv() == nil {
		return false, errors.New("no JNIEnv")
	}

	st.devbuf = C.ml_ffmc_hwdevice_alloc()
	if st.devbuf == nil {
		return false, errors.New("hwdevice_ctx_alloc failed")
	}
	if ret := C.ml_ffmc_hwdevice_init(st.devbuf, st.surface); ret < 0 {
		return false, fmt.Errorf("hwdevice_ctx_init failed: %d", int(ret))
	}

	ctx := C.ml_ffmc_alloc_ctx(st.codec)
	if ctx == nil {
		return false, errors.New("alloc_context3 failed")
	}
	fail := func(err error) (bool, error) {
		C.ml_ffmc_free_ctx(&ctx)
		return false, err
	}
	if C.copy_codec_context(ctx, st.params) < 0 {
		return fail(errors.New("codec parameters copy failed"))
	}
	if len(harvested) > 0 && C.ml_ffmc_set_extradata(ctx,
		unsafe.Pointer(&harvested[0]), C.int(len(harvested))) < 0 {
		return fail(errors.New("extradata alloc failed"))
	}
	C.ml_ffmc_configure(ctx)
	C.ml_ffmc_set_hwdevice(ctx, C.ml_ffmc_buffer_ref(st.devbuf))
	if ret := C.ml_ffmc_open(ctx, st.codec,
		C.int(st.width), C.int(st.height)); ret < 0 {
		return fail(fmt.Errorf("avcodec_open2 failed: %d", int(ret)))
	}

	mc.Ctx = libav.WrapAVCodecContext(ctx)
	lavTS.Debug("Video", "FFmpeg MediaCodec (NDK) opened")
	return true, nil
}

func (st *ffmcState) send(mc *mediacore.MediaCodec, vd *decoder.VideoDecoder,
	mq *mediacore.MediaQueue, mb *mediacore.MediaBuf) {
	ffmcSend(mc, vd, st, mb)
	ffmcReceive(mc, st, vd, mq)
}

// drain — C: EOS — feed a NULL packet and take the remaining frames.
func (st *ffmcState) drain(mc *mediacore.MediaCodec, vd *decoder.VideoDecoder,
	mq *mediacore.MediaQueue) {
	avcodecSendPacket(mc.Ctx, nil)
	ffmcReceive(mc, st, vd, mq)
}

// reset — C: android_codec_flush → MediaCodec.flush.
// avcodec_flush_buffers forwards to ff_mediacodec_dec_flush which
// flushes the codec and releases pending output buffers.
func (st *ffmcState) reset(mc *mediacore.MediaCodec) {
	avcodecFlushBuffers(mc.Ctx)
}

// release closes the decoder, which disconnects it from the surface.
func (st *ffmcState) release(mc *mediacore.MediaCodec) {
	if mc.Ctx != nil {
		libav.AvcodecFreeContext(mc.Ctx)
		mc.Ctx = nil
	}
	// The device ctx does not own the surface global ref — delete it
	// after the decoder is gone.
	if st.devbuf != nil {
		C.ml_ffmc_buffer_unref(&st.devbuf)
		st.devbuf = nil
	}
	if st.surface != nil {
		deleteSurface(st.surface)
		st.surface = nil
	}
	st.forget()
	st.h264Parser = decoder.H264Parser{}
}

// deleteSurface gives back the global ref of a Surface. A thread that cannot
// attach to the JVM leaves it to another one.
func deleteSurface(ref unsafe.Pointer) {
	del := func() bool {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		env := jniEnv()
		if env != nil {
			C.ml_ffmc_delete_global_ref(unsafe.Pointer(env), ref)
		}
		return env != nil
	}
	if !del() {
		// A new goroutine cannot run on a thread that is locked here.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		done := make(chan bool)
		go func() { done <- del() }()
		if !<-done {
			lavTS.Error("MediaCodec", "the Surface reference is leaked")
		}
	}
}

// close frees everything. The generic media_codec deref has already freed
// mc.Ctx when it calls this.
func (st *ffmcState) close(mc *mediacore.MediaCodec) {
	st.release(mc)
	if st.params != nil {
		C.ml_ffmc_free_ctx(&st.params)
	}
	if st.frame != nil {
		libav.AvFrameFree(st.frame)
		st.frame = nil
	}
}

// ffmcOpen — media_codec open callback. Picks the FFmpeg *_mediacodec
// decoder and keeps what opening it needs; the Surface is bound and the
// decoder opened when the first buffer is decoded (see lateCodec).
func ffmcOpen(mc *mediacore.MediaCodec, mcp *mediacore.MediaCodecParams,
	mp *mediacore.MediaPipe) int {
	// arch.JVM is populated by JNI_OnLoad — which runs after Go init
	// — so register it lazily here; av_jni_set_java_vm is idempotent.
	C.ml_ffmc_set_jvm(unsafe.Pointer(arch.JVM))

	if mp.Sys.VS.VideoAccel == 0 {
		lavTS.Debug("Video", "MediaCodec skipped: VideoAccel setting is 0")
		return 1
	}

	name := ffmcDecoderName(mc.CodecID)
	if name == "" {
		lavTS.Debug("Video", "MediaCodec skipped: codec_id=%d not in list",
			int(mc.CodecID))
		return 1
	}

	cname := C.CString(name)
	codec := C.ml_ffmc_find_decoder(cname)
	C.free(unsafe.Pointer(cname))
	if codec == nil {
		lavTS.Debug("Video", "MediaCodec skipped: %s not built", name)
		return 1
	}
	if mp.SetVideoCodec == nil {
		lavTS.Debug("Video", "MediaCodec skipped: no output surface")
		return 1
	}

	params := C.ml_ffmc_alloc_ctx(codec)
	if params == nil {
		lavTS.Debug("Video", "MediaCodec skipped: alloc_context3 failed")
		return 1
	}
	fail := func(what string) int {
		lavTS.Debug("Video", "MediaCodec skipped: %s", what)
		C.ml_ffmc_free_ctx(&params)
		return 1
	}

	// Same codecpar/extradata plumbing as MediaCodecCreateLavc —
	// the mediacodec decoder parses avcC/hvcC extradata itself and
	// applies mp4toannexb internally for AVC input.
	if mc.FmtCtx != nil {
		C.copy_codec_context(params, mc.FmtCtx.CPtr())
	}
	var extra []byte
	w, h := 0, 0
	if mcp != nil {
		w, h = mcp.Width, mcp.Height
		extra = append(extra, mcp.ExtraData...)
	}
	if len(extra) > 0 && C.ml_ffmc_set_extradata(params,
		unsafe.Pointer(&extra[0]), C.int(len(extra))) < 0 {
		return fail("extradata alloc failed")
	}

	st := &ffmcState{codec: codec, params: params, width: w, height: h, mp: mp}
	st.fi.DARNum = w
	st.fi.DARDen = h
	if mc.SARNum != 0 {
		st.fi.DARNum *= mc.SARNum
		st.fi.DARDen *= mc.SARDen
	}
	st.fi.Height = h
	st.frame = libav.AvFrameAlloc()
	if st.frame == nil {
		return fail("frame alloc failed")
	}

	newLateCodec(mc, st, func(mc *mediacore.MediaCodec) error {
		return MediaCodecCreateLavc(mc, &mediacore.MediaCodecParams{
			ExtraData: extra, Width: w, Height: h}, mp)
	})
	return 0
}

func init() {
	C.ml_ffmc_install_log()
	// C: REGISTER_CODEC(android_codec_init, android_codec_create, 100)
	// — ahead of the lavc fallback (prio 1000).
	mediacore.MediaRegisterCodec(&mediacore.CodecDef{
		Open: ffmcOpen,
		Prio: 100,
	})
}
