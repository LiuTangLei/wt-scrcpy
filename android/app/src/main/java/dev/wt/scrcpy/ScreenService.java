package dev.wt.scrcpy;

import android.content.Context;
import android.net.Credentials;
import android.net.LocalServerSocket;
import android.net.LocalSocket;
import android.os.Binder;
import android.os.ParcelFileDescriptor;
import android.os.SystemClock;
import android.system.Os;
import android.system.OsConstants;
import android.system.StructPollfd;
import android.util.Log;

import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.security.SecureRandom;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.Locale;
import java.util.concurrent.TimeUnit;

/** Runs in Shizuku's shell process. Only a verified, fixed scrcpy server
 * can be launched. This process never receives credentials or network data. */
public final class ScreenService extends IScreen.Stub {
    private static final String TAG = "WtScreen";
    private final Context context;
    private final SecureRandom random = new SecureRandom();
    private volatile Process child;

    public ScreenService(Context context) {
        this.context = context;
    }

    private void checkCaller() {
        if (android.os.Process.myUid() != 2000 || Binder.getCallingUid() != context.getApplicationInfo().uid) {
            throw new SecurityException("Only the owning app may use this shell service");
        }
    }

    // Android requires a read-only code file. Set it before writing, keep
    // the original fd while hashing and unlink as soon as ART has loaded it.
    private File stage() throws Exception {
        File jar = File.createTempFile("wt-", ".jar", new File("/data/local/tmp"));
        try {
            MessageDigest digest = MessageDigest.getInstance("SHA-256");
            try (InputStream in = context.getAssets().open("wt-server-v" + BuildConfig.SCRCPY_VERSION + ".jar");
                 FileOutputStream out = new FileOutputStream(jar)) {
                Os.chmod(jar.getPath(), 0400);
                byte[] buf = new byte[16384];
                for (int n; (n = in.read(buf)) != -1;) {
                    digest.update(buf, 0, n);
                    out.write(buf, 0, n);
                }
            }
            StringBuilder hex = new StringBuilder();
            for (byte b : digest.digest()) hex.append(String.format(Locale.ROOT, "%02x", b & 255));
            if (!BuildConfig.SERVER_SHA256.contentEquals(hex)) throw new IOException("Invalid server");
            return jar;
        } catch (Exception e) {
            jar.delete();
            throw e;
        }
    }

    private ProcessBuilder server(File jar, String... options) {
        List<String> argv = new ArrayList<>(Arrays.asList("/system/bin/app_process", "/",
                "com.genymobile.scrcpy.Server", BuildConfig.SCRCPY_VERSION));
        argv.addAll(Arrays.asList(options));
        ProcessBuilder pb = new ProcessBuilder(argv).redirectErrorStream(true);
        pb.environment().put("CLASSPATH", jar.getAbsolutePath());
        return pb;
    }

    @Override public synchronized String encoders() {
        checkCaller();
        File jar = null;
        try {
            jar = stage();
            Process p = child = server(jar, "list_encoders=true", "cleanup=false").start();
            ByteArrayOutputStream listing = new ByteArrayOutputStream();
            try (InputStream in = p.getInputStream()) {
                byte[] buf = new byte[4096];
                for (int n; (n = in.read(buf)) != -1;) {
                    if (listing.size() + n > 256 * 1024) throw new IOException("Unexpected encoder list");
                    listing.write(buf, 0, n);
                }
            }
            if (p.waitFor() != 0) throw new IOException("Encoder query failed");
            return listing.toString(StandardCharsets.UTF_8.name());
        } catch (Exception e) {
            Log.w(TAG, "Encoder query failed", e);
            return null;
        } finally {
            stopChild();
            if (jar != null) jar.delete();
        }
    }

    @Override public synchronized ParcelFileDescriptor[] capture(String[] options) {
        checkCaller();
        if (!CaptureOptions.valid(options)) throw new IllegalArgumentException("Unsupported capture options");
        String id = String.format(Locale.ROOT, "%08x", random.nextInt() & 0x7fffffff);
        ParcelFileDescriptor[] result = new ParcelFileDescriptor[options[1].endsWith("true") ? 3 : 2];
        File jar = null;
        try (LocalServerSocket server = new LocalServerSocket("scrcpy_" + id)) {
            Process previous = child;
            if (previous != null && !previous.waitFor(500, TimeUnit.MILLISECONDS)) stopChild();
            jar = stage();
            ProcessBuilder pb = server(jar, "scid=" + id, "cleanup=false");
            pb.command().addAll(Arrays.asList(options));
            child = pb.redirectOutput(new File("/dev/null")).start();
            StructPollfd poll = new StructPollfd();
            poll.fd = server.getFileDescriptor();
            poll.events = (short) OsConstants.POLLIN;
            long deadline = SystemClock.elapsedRealtime() + 7000;
            int peer = -1;
            for (int i = 0; i < result.length; i++) {
                while (Os.poll(new StructPollfd[]{poll}, 150) == 0) {
                    if (!child.isAlive() || SystemClock.elapsedRealtime() >= deadline) {
                        throw new IOException("No response from scrcpy");
                    }
                }
                try (LocalSocket socket = server.accept()) {
                    Credentials who = socket.getPeerCredentials();
                    if (who.getUid() != android.os.Process.myUid() || (i > 0 && who.getPid() != peer)) {
                        throw new SecurityException("Unexpected scrcpy peer");
                    }
                    peer = who.getPid();
                    result[i] = ParcelFileDescriptor.dup(socket.getFileDescriptor());
                }
            }
            return result;
        } catch (Exception e) {
            Log.w(TAG, "Screen setup failed", e);
            for (ParcelFileDescriptor fd : result) {
                if (fd != null) try { fd.close(); } catch (IOException ignored) {}
            }
            stopChild();
            return null;
        } finally {
            if (jar != null) jar.delete();
        }
    }

    private void stopChild() {
        Process p = child;
        if (p != null && p.isAlive()) p.destroyForcibly();
        child = null;
    }

    @Override public void destroy() {
        // Give the controller time to send final touch-up events before
        // forcing down a slow or unresponsive scrcpy child.
        Process p = child;
        if (p != null) {
            try { p.waitFor(400, TimeUnit.MILLISECONDS); }
            catch (InterruptedException e) { Thread.currentThread().interrupt(); }
        }
        stopChild();
        System.exit(0);
    }
}
