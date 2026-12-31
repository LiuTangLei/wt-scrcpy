package dev.wt.scrcpy;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.BroadcastReceiver;
import android.content.ComponentName;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.content.ServiceConnection;
import android.content.pm.PackageManager;
import android.content.pm.ServiceInfo;
import android.net.ConnectivityManager;
import android.net.Network;
import android.os.Handler;
import android.os.Build;
import android.os.IBinder;
import android.os.Looper;
import android.os.RemoteException;
import android.util.Log;

import rikka.shizuku.Shizuku;

public final class RelayService extends Service implements ServiceConnection {
    static final String RETRY = "dev.wt.scrcpy.RETRY";
    static final String STOP = "dev.wt.scrcpy.STOP";
    static final String CHANNEL = "remote_control";
    static final int NOTICE = 41;

    // Main-thread state shared with the visible activity. No secrets or
    // commands cross an exported component or a broadcast receiver.
    static boolean running;
    static String endpoint;
    static String browserPage;
    static int status = R.string.offline;
    static Runnable observer;

    private final Handler main = new Handler(Looper.getMainLooper());
    private final Shizuku.OnBinderDeadListener death = () -> main.post(this::lost);
    private Shizuku.UserServiceArgs args;
    private Bridge bridge;
    private boolean closed;
    private String key, ca;

    static boolean canRetry() {
        return running && (status == R.string.unreachable || status == R.string.dns
                || status == R.string.reconnecting || status == R.string.occupied);
    }

    private void retryNow() {
        if (!canRetry() || closed || bridge == null) return;
        bridge.retryNow();
        update("connecting");
    }

    // A changed default network can shorten backoff. It never interrupts
    // a working connection or overrides another device on the relay.
    private final ConnectivityManager.NetworkCallback network = new ConnectivityManager.NetworkCallback() {
        private boolean initial = true;
        @Override public void onAvailable(Network network) {
            // Registration also reports the existing default network.
            if (!initial && status == R.string.connecting && bridge != null && !closed) bridge.retryNow();
            else if (status != R.string.occupied) retryNow();
            initial = false;
        }
    };

    static boolean channelBlocked(NotificationManager nm) {
        NotificationChannel channel = nm.getNotificationChannel(CHANNEL);
        return channel != null && channel.getImportance() == NotificationManager.IMPORTANCE_NONE;
    }

    // Never keep sharing after the local stop control becomes invisible.
    private final BroadcastReceiver notifications = new BroadcastReceiver() {
        @Override public void onReceive(Context context, Intent intent) {
            NotificationManager nm = getSystemService(NotificationManager.class);
            if (!nm.areNotificationsEnabled() || channelBlocked(nm)) finish(R.string.need_notifications);
        }
    };

    @Override public void onCreate() {
        super.onCreate();
        IntentFilter filter = new IntentFilter(NotificationManager.ACTION_APP_BLOCK_STATE_CHANGED);
        filter.addAction(NotificationManager.ACTION_NOTIFICATION_CHANNEL_BLOCK_STATE_CHANGED);
        if (Build.VERSION.SDK_INT >= 33) registerReceiver(notifications, filter, RECEIVER_NOT_EXPORTED);
        else registerReceiver(notifications, filter);
        getSystemService(ConnectivityManager.class).registerDefaultNetworkCallback(network, main);
    }

    private static void publish(int next) {
        status = next;
        if (observer != null) observer.run();
    }

    private Notification notification(int text) {
        Intent show = new Intent(this, MainActivity.class).addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP);
        Intent stop = new Intent(this, RelayService.class).setAction(STOP);
        PendingIntent openApp = PendingIntent.getActivity(this, 1, show, PendingIntent.FLAG_IMMUTABLE);
        PendingIntent end = PendingIntent.getService(this, 2, stop, PendingIntent.FLAG_IMMUTABLE);
        Notification.Builder notice = new Notification.Builder(this, CHANNEL)
                .setSmallIcon(R.drawable.ic_notice)
                .setContentTitle(getString(R.string.notification_title))
                .setContentText(getString(text))
                .setContentIntent(openApp)
                .setDeleteIntent(end)
                .setOnlyAlertOnce(true)
                .setOngoing(true)
                .setVisibility(Notification.VISIBILITY_PRIVATE)
                .addAction(new Notification.Action.Builder(null, getString(R.string.stop), end).build());
        if (Build.VERSION.SDK_INT >= 31) {
            notice.setForegroundServiceBehavior(Notification.FOREGROUND_SERVICE_IMMEDIATE);
        }
        return notice.build();
    }

    @Override public int onStartCommand(Intent intent, int flags, int startId) {
        if (intent == null || STOP.equals(intent.getAction())) {
            finish(R.string.offline);
            return START_NOT_STICKY;
        }
        if (RETRY.equals(intent.getAction())) {
            if (running) retryNow();
            else stopSelf();
            return START_NOT_STICKY;
        }
        if (running || closed) return START_NOT_STICKY;
        endpoint = intent.getStringExtra("origin");
        key = intent.getStringExtra("key");
        ca = intent.getStringExtra("ca");
        intent.removeExtra("key");
        NotificationManager nm = getSystemService(NotificationManager.class);
        nm.createNotificationChannel(new NotificationChannel(CHANNEL, getString(R.string.channel), NotificationManager.IMPORTANCE_LOW));
        if (endpoint == null || key == null || ca == null || !nm.areNotificationsEnabled()
                || channelBlocked(nm)) {
            finish(R.string.need_notifications);
            return START_NOT_STICKY;
        }
        running = true;
        startForeground(NOTICE, notification(R.string.preparing), ServiceInfo.FOREGROUND_SERVICE_TYPE_CONNECTED_DEVICE);
        publish(R.string.preparing);
        try {
            if (!authorized()) {
                lost();
                return START_NOT_STICKY;
            }
            args = new Shizuku.UserServiceArgs(new ComponentName(this, ScreenService.class))
                    .processNameSuffix("capture").daemon(false).version(BuildConfig.VERSION_CODE);
            Shizuku.addBinderDeadListener(death);
            Shizuku.bindUserService(args, this);
            main.postDelayed(() -> {
                if (status == R.string.preparing) lost();
            }, 15000);
        } catch (RuntimeException e) {
            lost();
        }
        return START_NOT_STICKY;
    }

    static boolean authorized() {
        try {
            return Shizuku.pingBinder() && !Shizuku.isPreV11() && Shizuku.getVersion() >= 13
                    && Shizuku.checkSelfPermission() == PackageManager.PERMISSION_GRANTED
                    && Shizuku.getUid() == 2000;
        } catch (RuntimeException e) {
            return false;
        }
    }

    @Override public void onServiceConnected(ComponentName name, IBinder binder) {
        if (closed || bridge != null) return;
        Bridge task = bridge = new Bridge(IScreen.Stub.asInterface(binder),
                value -> main.post(() -> update(value)));
        String origin = endpoint;
        String token = key;
        key = null;
        new Thread(() -> {
            try {
                task.connect(origin, token, ca);
            } catch (RemoteException | RuntimeException e) {
                Log.w("WtRelay", "Android capture service ended", e);
            } finally {
                main.post(this::lost);
            }
        }, "wt-device").start();
    }

    private void update(String state) {
        if (closed) return;
        if (state.startsWith("online ")) {
            browserPage = state.substring("online ".length());
            state = "online";
        }
        int text;
        switch (state) {
            case "connecting": text = R.string.connecting; break;
            case "online": text = R.string.online; break;
            case "active": text = R.string.active; break;
            case "reconnecting": text = R.string.reconnecting; break;
            case "dns": text = R.string.dns; break;
            case "unreachable": text = R.string.unreachable; break;
            case "occupied": text = R.string.occupied; break;
            case "rejected": finish(R.string.rejected); return;
            case "certificate": finish(R.string.bad_ca); return;
            case "endpoint": finish(R.string.bad_endpoint); return;
            case "encoder": finish(R.string.no_encoder); return;
            default: lost(); return;
        }
        NotificationManager nm = getSystemService(NotificationManager.class);
        if (!authorized()) {
            lost();
        } else if (!nm.areNotificationsEnabled() || channelBlocked(nm)) {
            finish(R.string.need_notifications);
        } else if (status != text) {
            nm.notify(NOTICE, notification(text));
            publish(text);
        }
    }

    @Override public void onServiceDisconnected(ComponentName name) { lost(); }
    @Override public IBinder onBind(Intent intent) { return null; }

    private void lost() { finish(R.string.lost); }

    private void finish(int last) {
        if (closed) return;
        closed = true;
        key = null;
        main.removeCallbacksAndMessages(null);
        if (bridge != null) bridge.cancel();
        if (args != null) {
            Shizuku.removeBinderDeadListener(death);
            try { Shizuku.unbindUserService(args, this, true); }
            catch (RuntimeException ignored) { /* The permission broker has already exited. */ }
        }
        running = false;
        endpoint = null;
        browserPage = null;
        stopForeground(STOP_FOREGROUND_REMOVE);
        publish(last);
        stopSelf();
    }

    @Override public void onDestroy() {
        getSystemService(ConnectivityManager.class).unregisterNetworkCallback(network);
        unregisterReceiver(notifications);
        finish(R.string.offline);
        super.onDestroy();
    }
}
