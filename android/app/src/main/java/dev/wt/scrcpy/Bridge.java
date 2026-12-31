package dev.wt.scrcpy;

import android.os.ParcelFileDescriptor;
import android.os.RemoteException;
import android.util.Log;

import java.io.IOException;
import java.util.function.Consumer;

/** One background thread owns JNI and Binder. Go owns media and control
 * descriptors from the instant openScreen returns successfully. */
final class Bridge {
    static { System.loadLibrary("mirror"); }
    private final IScreen screen;
    private final Consumer<String> status;
    private long handle;
    private boolean stopped;

    Bridge(IScreen screen, Consumer<String> status) {
        this.screen = screen;
        this.status = status;
    }

    private native long create();
    private native void run(long id, String host, String key, String encoders, String ca);
    private native void retry(long id);
    private native void stop(long id);
    private native void dispose(long id);

    void connect(String host, String key, String ca) throws RemoteException {
        String encoders = screen.encoders();
        if (encoders == null || !encoders.contains("--video-codec=")) {
            onState("encoder");
            return;
        }
        synchronized (this) {
            if (stopped) return;
            handle = create();
        }
        try {
            run(handle, host, key, encoders, ca);
        } finally {
            synchronized (this) {
                dispose(handle);
                handle = 0;
            }
        }
    }

    synchronized void retryNow() {
        if (handle != 0 && !stopped) retry(handle);
    }

    synchronized void cancel() {
        stopped = true;
        if (handle != 0) stop(handle);
    }

    private void onState(String state) {
        status.accept(state);
    }

    private int[] openScreen(String request) {
        ParcelFileDescriptor[] sockets = null;
        try {
            sockets = screen.capture(request.split("\n"));
            if (sockets == null || (sockets.length != 2 && sockets.length != 3)) return null;
            for (ParcelFileDescriptor fd : sockets) {
                if (fd == null || !fd.getFileDescriptor().valid()) return null;
            }
            return new int[]{sockets[0].detachFd(),
                    sockets.length == 3 ? sockets[1].detachFd() : -1,
                    sockets[sockets.length - 1].detachFd()};
        } catch (RemoteException | RuntimeException e) {
            Log.w("WtBridge", "Screen service unavailable", e);
            return null;
        } finally {
            if (sockets != null) for (ParcelFileDescriptor fd : sockets) {
                if (fd != null) try { fd.close(); } catch (IOException ignored) {}
            }
        }
    }
}
