package main

/*
#include <jni.h>
#include <stdlib.h>

static const char* chars(JNIEnv* env, jstring in) {
	return (*env)->GetStringUTFChars(env, in, NULL);
}
static void releaseChars(JNIEnv* env, jstring in, const char* p) {
	(*env)->ReleaseStringUTFChars(env, in, p);
}
static void notifyState(JNIEnv* env, jobject self, const char* state) {
	jclass cls = (*env)->GetObjectClass(env, self);
	jmethodID fn = (*env)->GetMethodID(env, cls, "onState", "(Ljava/lang/String;)V");
	jstring s = (*env)->NewStringUTF(env, state);
	(*env)->CallVoidMethod(env, self, fn, s);
	(*env)->DeleteLocalRef(env, s);
	(*env)->DeleteLocalRef(env, cls);
}
static int capture(JNIEnv* env, jobject self, const char* options, jint* fds) {
	jclass cls = (*env)->GetObjectClass(env, self);
	jmethodID fn = (*env)->GetMethodID(env, cls, "openScreen", "(Ljava/lang/String;)[I");
	jstring request = (*env)->NewStringUTF(env, options);
	jintArray sockets = (*env)->CallObjectMethod(env, self, fn, request);
	(*env)->DeleteLocalRef(env, request);
	(*env)->DeleteLocalRef(env, cls);
	if (sockets == NULL) return 0;
	(*env)->GetIntArrayRegion(env, sockets, 0, 3, fds);
	(*env)->DeleteLocalRef(env, sockets);
	return 1;
}
*/
import "C"

import (
	"context"
	"errors"
	"net"
	"os"
	"runtime"
	"runtime/cgo"
	"strings"
	"time"
	"unsafe"
)

// This shared library is entered through JNI. With no reference to the
// CLI here, the linker can discard the web client, launcher and relay.
func main() {}

type mobileRun struct {
	ctx    context.Context
	cancel context.CancelFunc
	retry  deviceRetry
}

// The Java owner serializes create/retry/stop/dispose. The handle remains valid
// until run has returned, including when the service is stopped mid-dial.

//export Java_dev_wt_scrcpy_Bridge_create
func Java_dev_wt_scrcpy_Bridge_create(env *C.JNIEnv, self C.jobject) C.jlong {
	ctx, cancel := context.WithCancel(context.Background())
	return C.jlong(cgo.NewHandle(&mobileRun{ctx: ctx, cancel: cancel}))
}

//export Java_dev_wt_scrcpy_Bridge_retry
func Java_dev_wt_scrcpy_Bridge_retry(env *C.JNIEnv, self C.jobject, id C.jlong) {
	cgo.Handle(id).Value().(*mobileRun).retry.replace(nil)
}

//export Java_dev_wt_scrcpy_Bridge_stop
func Java_dev_wt_scrcpy_Bridge_stop(env *C.JNIEnv, self C.jobject, id C.jlong) {
	cgo.Handle(id).Value().(*mobileRun).cancel()
}

//export Java_dev_wt_scrcpy_Bridge_dispose
func Java_dev_wt_scrcpy_Bridge_dispose(env *C.JNIEnv, self C.jobject, id C.jlong) {
	h := cgo.Handle(id)
	h.Value().(*mobileRun).cancel()
	h.Delete()
}

//export Java_dev_wt_scrcpy_Bridge_run
func Java_dev_wt_scrcpy_Bridge_run(env *C.JNIEnv, self C.jobject, id C.jlong, host, key, list, ca C.jstring) {
	// Only runDevice's calling thread accesses this JNI environment. All
	// per-packet work uses the socket FDs directly, outside Java and Binder.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	text := func(s C.jstring) string {
		c := C.chars(env, s)
		defer C.releaseChars(env, s, c)
		return C.GoString(c)
	}
	state := func(status string) {
		p := C.CString(status)
		defer C.free(unsafe.Pointer(p))
		C.notifyState(env, self, p)
	}
	encoders := text(list)
	start := func(parent context.Context, q profile, h hello) (*mirror, error) {
		ctx, cancel := context.WithTimeout(parent, 12*time.Second)
		defer cancel()
		m := &mirror{cancel: func() {}}
		if err := m.negotiate(encoders, h); err != nil {
			return nil, err
		}
		arg := C.CString(strings.Join(m.options(q, h.Audio), "\n"))
		defer C.free(unsafe.Pointer(arg))
		var fds [3]C.jint
		if C.capture(env, self, arg, &fds[0]) == 0 {
			return nil, errors.New("scrcpy service failed to open the screen")
		}
		var err error
		for i, dst := range []*net.Conn{&m.video, &m.audio, &m.control} {
			if fds[i] < 0 {
				continue
			}
			file := os.NewFile(uintptr(fds[i]), "scrcpy")
			if err == nil {
				*dst, err = net.FileConn(file)
			}
			file.Close()
		}
		if err == nil && (m.video == nil || m.control == nil || (h.Audio && m.audio == nil)) {
			err = errors.New("incomplete scrcpy connection")
		}
		if err == nil {
			err = m.readMetadata(ctx)
		}
		if err != nil {
			m.close()
			return nil, err
		}
		return m, nil
	}
	// A manually entered IPv6 address may use expanded groups. Match
	// the canonical Origin that the relay and browser compare.
	origin, err := normalizeAddress(text(host))
	if err != nil {
		state("endpoint")
		return
	}
	device := access{origin: origin, key: text(key)}
	var bundle []byte
	if trust := text(ca); strings.HasPrefix(trust, proxyHeader+"\n") {
		device.page, device.issuer, err = proxyTrust(trust)
		if err != nil {
			state("certificate")
			return
		}
	} else if trust != "" {
		bundle = []byte(trust)
	}
	roots, err := device.roots(bundle)
	if err != nil {
		state("certificate")
		return
	}
	task := cgo.Handle(id).Value().(*mobileRun)
	err = runDevice(task.ctx, device, start, roots, state, &task.retry)
	switch err {
	case nil:
	case errDeviceKey:
		state("rejected")
	case errRelayCert:
		state("certificate")
	default:
		state("endpoint")
	}
}
