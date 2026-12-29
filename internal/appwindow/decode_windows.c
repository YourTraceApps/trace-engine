//go:build cgo

// Turns H.264 into pictures with the decoder that comes with Windows.
#define COBJMACROS
#define INITGUID
#include <windows.h>
#include <initguid.h>
#include <mfapi.h>
#include <mfidl.h>
#include <mferror.h>
#include <mftransform.h>
#include "decode_windows.h"

DEFINE_GUID(te_decoder, 0x62CE7E72, 0x4C71, 0x4d20, 0xB1, 0x5D, 0x45, 0x28, 0x31, 0xA8, 0x7D, 0x9D);
DEFINE_GUID(te_low_latency, 0x9c27891a, 0xed7a, 0x40e1, 0x88, 0xe8, 0xb2, 0x27, 0x27, 0xa0, 0x24, 0xee);

struct te_dec {
	IMFTransform *t;
	int w, h;           // the picture
	int stride, tall;   // the rows it comes in
	LONGLONG time;
};

// Found when needed: some kinds of Windows come without these.
static HRESULT(WINAPI *start)(ULONG, DWORD);
static HRESULT(WINAPI *new_type)(IMFMediaType **);
static HRESULT(WINAPI *new_sample)(IMFSample **);
static HRESULT(WINAPI *new_buffer)(DWORD, IMFMediaBuffer **);

static int ready(void) {
	static int done;
	if (done) return done > 0;
	done = -1;
	HMODULE m = LoadLibraryExW(L"mfplat.dll", NULL, LOAD_LIBRARY_SEARCH_SYSTEM32);
	if (!m) return 0;
	start = (void *)GetProcAddress(m, "MFStartup");
	new_type = (void *)GetProcAddress(m, "MFCreateMediaType");
	new_sample = (void *)GetProcAddress(m, "MFCreateSample");
	new_buffer = (void *)GetProcAddress(m, "MFCreateMemoryBuffer");
	if (!start || !new_type || !new_sample || !new_buffer) return 0;
	if (FAILED(start(MF_VERSION, 1 /* MFSTARTUP_LITE */))) return 0;
	done = 1;
	return 1;
}

// choose_output asks for NV12, and learns how its rows are laid out.
static int choose_output(te_dec *d) {
	for (DWORD i = 0;; i++) {
		IMFMediaType *mt = NULL;
		if (FAILED(IMFTransform_GetOutputAvailableType(d->t, 0, i, &mt))) return 0;
		GUID sub;
		if (SUCCEEDED(IMFMediaType_GetGUID(mt, &MF_MT_SUBTYPE, &sub)) && IsEqualGUID(&sub, &MFVideoFormat_NV12)) {
			UINT64 size = 0;
			UINT32 stride = 0;
			d->stride = d->w;
			d->tall = d->h;
			if (SUCCEEDED(IMFMediaType_GetUINT64(mt, &MF_MT_FRAME_SIZE, &size)) && size) {
				d->stride = (int)(size >> 32);
				d->tall = (int)(size & 0xffffffff);
			}
			if (SUCCEEDED(IMFMediaType_GetUINT32(mt, &MF_MT_DEFAULT_STRIDE, &stride)) && (int)stride > 0) d->stride = (int)stride;
			HRESULT hr = IMFTransform_SetOutputType(d->t, 0, mt, 0);
			IMFMediaType_Release(mt);
			return SUCCEEDED(hr);
		}
		IMFMediaType_Release(mt);
	}
}

te_dec *te_dec_new(int w, int h) {
	CoInitializeEx(NULL, COINIT_MULTITHREADED);
	if (!ready()) return NULL;
	te_dec *d = calloc(1, sizeof *d);
	if (!d) return NULL;
	d->w = w;
	d->h = h;
	if (FAILED(CoCreateInstance(&te_decoder, NULL, CLSCTX_INPROC_SERVER, &IID_IMFTransform, (void **)&d->t))) goto bad;
	IMFAttributes *at = NULL;
	if (SUCCEEDED(IMFTransform_GetAttributes(d->t, &at)) && at) {
		IMFAttributes_SetUINT32(at, &te_low_latency, 1); // no picture is kept back
		IMFAttributes_Release(at);
	}
	IMFMediaType *mt = NULL;
	if (FAILED(new_type(&mt))) goto bad;
	IMFMediaType_SetGUID(mt, &MF_MT_MAJOR_TYPE, &MFMediaType_Video);
	IMFMediaType_SetGUID(mt, &MF_MT_SUBTYPE, &MFVideoFormat_H264);
	IMFMediaType_SetUINT64(mt, &MF_MT_FRAME_SIZE, ((UINT64)w << 32) | (UINT32)h);
	IMFMediaType_SetUINT32(mt, &MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive);
	HRESULT hr = IMFTransform_SetInputType(d->t, 0, mt, 0);
	IMFMediaType_Release(mt);
	if (FAILED(hr) || !choose_output(d)) goto bad;
	IMFTransform_ProcessMessage(d->t, MFT_MESSAGE_NOTIFY_BEGIN_STREAMING, 0);
	IMFTransform_ProcessMessage(d->t, MFT_MESSAGE_NOTIFY_START_OF_STREAM, 0);
	return d;
bad:
	te_dec_free(d);
	return NULL;
}

void te_dec_free(te_dec *d) {
	if (!d) return;
	if (d->t) IMFTransform_Release(d->t);
	free(d);
}

// copy_out puts the picture in out: w by h NV12 with nothing between rows.
static int copy_out(te_dec *d, IMFSample *s, unsigned char *out) {
	IMFMediaBuffer *b = NULL;
	BYTE *p = NULL;
	DWORD n = 0;
	int ok = 0;
	if (FAILED(IMFSample_ConvertToContiguousBuffer(s, &b))) return 0;
	if (SUCCEEDED(IMFMediaBuffer_Lock(b, &p, NULL, &n))) {
		size_t st = d->stride, tall = d->tall;
		if (d->stride >= d->w && d->tall >= d->h && (size_t)n >= st * tall + st * ((d->h + 1) / 2)) {
			for (int y = 0; y < d->h; y++) memcpy(out + (size_t)y * d->w, p + y * st, d->w);
			for (int y = 0; y < d->h / 2; y++) memcpy(out + (size_t)(d->h + y) * d->w, p + (tall + y) * st, d->w);
			ok = 1;
		}
		IMFMediaBuffer_Unlock(b);
	}
	IMFMediaBuffer_Release(b);
	return ok;
}

// drain takes every picture that is ready: 1 if there was one, -1 if the
// decoder has failed.
static int drain(te_dec *d, unsigned char *out) {
	int got = 0;
	for (int tries = 0; tries < 64; tries++) {
		MFT_OUTPUT_STREAM_INFO info;
		memset(&info, 0, sizeof info);
		if (FAILED(IMFTransform_GetOutputStreamInfo(d->t, 0, &info))) return -1;
		MFT_OUTPUT_DATA_BUFFER o;
		memset(&o, 0, sizeof o);
		if (!(info.dwFlags & (MFT_OUTPUT_STREAM_PROVIDES_SAMPLES | MFT_OUTPUT_STREAM_CAN_PROVIDE_SAMPLES))) {
			DWORD need = (DWORD)(d->stride * d->tall * 3 / 2);
			IMFMediaBuffer *b = NULL;
			if (FAILED(new_sample(&o.pSample))) return -1;
			if (FAILED(new_buffer(info.cbSize > need ? info.cbSize : need, &b))) {
				IMFSample_Release(o.pSample);
				return -1;
			}
			IMFSample_AddBuffer(o.pSample, b);
			IMFMediaBuffer_Release(b);
		}
		DWORD status = 0;
		HRESULT hr = IMFTransform_ProcessOutput(d->t, 0, 1, &o, &status);
		if (o.pEvents) IMFCollection_Release(o.pEvents);
		if (SUCCEEDED(hr) && o.pSample && copy_out(d, o.pSample, out)) got = 1;
		if (o.pSample) IMFSample_Release(o.pSample);
		if (hr == MF_E_TRANSFORM_STREAM_CHANGE) {
			if (!choose_output(d)) return -1;
			continue;
		}
		if (hr == MF_E_TRANSFORM_NEED_MORE_INPUT) return got;
		if (FAILED(hr)) return -1;
	}
	return got;
}

int te_dec_feed(te_dec *d, const unsigned char *data, int len, unsigned char *out) {
	IMFMediaBuffer *b = NULL;
	IMFSample *s = NULL;
	BYTE *p = NULL;
	int got = -1;
	if (FAILED(new_buffer(len, &b))) return -1;
	if (FAILED(IMFMediaBuffer_Lock(b, &p, NULL, NULL))) goto end;
	memcpy(p, data, len);
	IMFMediaBuffer_Unlock(b);
	IMFMediaBuffer_SetCurrentLength(b, len);
	if (FAILED(new_sample(&s))) goto end;
	IMFSample_AddBuffer(s, b);
	IMFSample_SetSampleTime(s, d->time);
	IMFSample_SetSampleDuration(s, 166667);
	d->time += 166667;
	int before = 0;
	HRESULT hr = IMFTransform_ProcessInput(d->t, 0, s, 0);
	if (hr == MF_E_NOTACCEPTING) {
		before = drain(d, out);
		if (before < 0) goto end;
		hr = IMFTransform_ProcessInput(d->t, 0, s, 0);
	}
	if (FAILED(hr)) goto end;
	got = drain(d, out);
	if (got == 0) got = before;
end:
	if (s) IMFSample_Release(s);
	IMFMediaBuffer_Release(b);
	return got;
}
