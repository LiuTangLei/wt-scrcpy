package dev.wt.scrcpy;

import android.Manifest;
import android.app.Activity;
import android.app.AlertDialog;
import android.app.NotificationManager;
import android.content.ActivityNotFoundException;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.content.res.ColorStateList;
import android.graphics.Insets;
import android.net.Uri;
import android.net.InetAddresses;
import android.os.Build;
import android.os.Bundle;
import android.provider.Settings;
import android.text.Editable;
import android.text.TextWatcher;
import android.view.View;
import android.view.WindowInsets;
import android.view.WindowManager;
import android.view.inputmethod.EditorInfo;
import android.widget.Button;
import android.widget.EditText;
import android.widget.TextView;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.net.URI;
import java.net.InetAddress;
import java.nio.charset.StandardCharsets;
import java.util.Locale;

import rikka.shizuku.Shizuku;

public final class MainActivity extends Activity {
    private static final int GRANT = 10, NOTIFY = 11, DEVICE = 12, CERT = 13, LAN = 14;
    private EditText host, key;
    private TextView heading, summary, auth, warning;
    private Button toggle, grant, trust;
    private String ca = "";

    private final Shizuku.OnBinderReceivedListener connected = this::showPermission;
    private final Shizuku.OnBinderDeadListener died = this::showPermission;
    private final Shizuku.OnRequestPermissionResultListener result = (code, value) -> {
        if (code != GRANT) return;
        showPermission();
        if (!RelayService.authorized()) warning(R.string.lost);
    };

    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        getWindow().setDecorFitsSystemWindows(false);
        if (Build.VERSION.SDK_INT >= 33) setRecentsScreenshotEnabled(false);
        setContentView(R.layout.main);
        findViewById(R.id.surface).setOnApplyWindowInsetsListener((v, insets) -> {
            Insets safe = insets.getInsets(WindowInsets.Type.systemBars() | WindowInsets.Type.displayCutout() | WindowInsets.Type.ime());
            int extra = Math.max(0, (v.getResources().getDisplayMetrics().widthPixels - safe.left - safe.right
                    - Math.round(520 * getResources().getDisplayMetrics().density)) / 2);
            v.setPadding(safe.left + extra, safe.top, safe.right + extra, safe.bottom);
            return WindowInsets.CONSUMED;
        });
        host = configureField(R.id.hostField, R.id.hostError);
        key = configureField(R.id.keyField, R.id.keyError);
        heading = findViewById(R.id.status);
        auth = findViewById(R.id.authState);
        summary = findViewById(R.id.summary);
        warning = findViewById(R.id.warning);
        toggle = findViewById(R.id.toggle);
        grant = findViewById(R.id.grant);
        trust = findViewById(R.id.trust);
        ((TextView) findViewById(R.id.version)).setText(getString(R.string.version_label, BuildConfig.VERSION_NAME, BuildConfig.SCRCPY_VERSION));
        findViewById(R.id.guide).setOnClickListener(v ->
                new AlertDialog.Builder(this).setTitle(R.string.guide).setMessage(R.string.steps)
                        .setPositiveButton(R.string.close, null)
                        .setNeutralButton(R.string.setup_link, (dialog, which) -> openGuide()).show());
        grant.setOnClickListener(v -> authorize());
        findViewById(R.id.home).setOnClickListener(v -> moveTaskToBack(true));
        findViewById(R.id.response).setOnClickListener(v -> startActivity(new Intent(this, ResponseActivity.class)));
        findViewById(R.id.importKey).setOnClickListener(v -> choose(DEVICE));
        trust.setOnClickListener(v -> {
            if (!ca.isEmpty()) {
                ca = "";
                trust.setText(R.string.system_ca);
            } else {
                new AlertDialog.Builder(this).setMessage(R.string.trust_confirm)
                        .setPositiveButton(R.string.choose, (d,w) -> choose(CERT))
                        .setNegativeButton(android.R.string.cancel, null).show();
            }
        });
        key.setOnFocusChangeListener((v, focus) -> {
            if (focus) protect();
        });
        key.setOnEditorActionListener((v, action, event) -> {
            if (action != EditorInfo.IME_ACTION_DONE) return false;
            start();
            return true;
        });
        toggle.setOnClickListener(v -> {
            if (RelayService.running) stopService(new Intent(this, RelayService.class));
            else start();
        });
    }

    // Popup errors cover the import button on small screens. Inline
    // messages leave both the file picker and the keyboard accessible.
    private EditText configureField(int id, int errorId) {
        EditText field = findViewById(id);
        View error = findViewById(errorId);
        field.addTextChangedListener(new TextWatcher() {
            @Override public void beforeTextChanged(CharSequence s, int start, int count, int after) {}
            @Override public void onTextChanged(CharSequence s, int start, int before, int count) {}
            @Override public void afterTextChanged(Editable text) {
                error.setVisibility(View.GONE);
            }
        });
        return field;
    }

    private void protect() {
        getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
    }

    @Override protected void onStart() {
        super.onStart();
        RelayService.observer = this::render;
        Shizuku.addBinderReceivedListener(connected);
        Shizuku.addBinderDeadListener(died);
        Shizuku.addRequestPermissionResultListener(result);
        render();
    }

    @Override protected void onStop() {
        RelayService.observer = null;
        Shizuku.removeBinderReceivedListener(connected);
        Shizuku.removeBinderDeadListener(died);
        Shizuku.removeRequestPermissionResultListener(result);
        super.onStop();
    }

    private void warning(int message) {
        warning.setVisibility(message == 0 ? View.GONE : View.VISIBLE);
        if (message != 0) warning.setText(message);
    }

    private void showPermission() {
        boolean granted = RelayService.authorized();
        auth.setText(granted ? R.string.authorized : Shizuku.pingBinder() ? R.string.not_granted : R.string.not_running);
        auth.setTextColor(granted ? 0xFF00776A : 0xFF486660);
        grant.setVisibility(granted ? View.GONE : View.VISIBLE);
        grant.setText(Shizuku.pingBinder() ? R.string.grant : R.string.open);
    }

    private void render() {
        boolean live = RelayService.running;
        int state = RelayService.status;
        if (state == R.string.need_notifications) {
            NotificationManager nm = getSystemService(NotificationManager.class);
            if (nm.areNotificationsEnabled() && !RelayService.channelBlocked(nm)) state = R.string.offline;
        }
        showPermission();
        heading.setText(live ? state : R.string.offline);
        int detail = R.string.preparing_body;
        if (state == R.string.online) detail = R.string.online_body;
        if (state == R.string.active) detail = R.string.active_body;
        if (state == R.string.reconnecting) detail = R.string.retry_body;
        if (state == R.string.occupied) detail = R.string.occupied_body;
        summary.setText(live ? detail : R.string.idle_body);
        findViewById(R.id.setup).setVisibility(live ? View.GONE : View.VISIBLE);
        findViewById(R.id.live).setVisibility(live ? View.VISIBLE : View.GONE);
        toggle.setText(live ? R.string.stop : R.string.start);
        toggle.setBackgroundTintList(ColorStateList.valueOf(live ? 0xFFA73528 : 0xFF00776A));
        warning(!live && state != R.string.offline ? state : 0);
        if (live) {
            boolean active = state == R.string.active;
            boolean waiting = state == R.string.online;
            TextView title = findViewById(R.id.liveHeading);
            title.setText(active ? R.string.sharing_heading : waiting ? R.string.live_heading : R.string.pending_heading);
            title.setTextColor(active ? 0xFFA73528 : 0xFF123E38);
            ((TextView) findViewById(R.id.liveBody)).setText(active ? R.string.sharing_body :
                    waiting ? R.string.live_body : R.string.pending_body);
            key.setText("");
            key.clearFocus();
            ca = "";
            trust.setText(R.string.system_ca);
            getWindow().clearFlags(WindowManager.LayoutParams.FLAG_SECURE);
            getWindow().getInsetsController().hide(WindowInsets.Type.ime());
        }
    }

    private void authorize() {
        warning(0);
        try {
            if (!Shizuku.pingBinder()) {
                Intent app = getPackageManager().getLaunchIntentForPackage("moe.shizuku.privileged.api");
                if (app == null) openGuide();
                else startActivity(app);
            } else if (Shizuku.isPreV11() || Shizuku.getVersion() < 13 || Shizuku.getUid() != 2000) {
                warning(R.string.shell_only);
            } else if (Shizuku.shouldShowRequestPermissionRationale()) {
                warning(R.string.lost);
                Intent app = getPackageManager().getLaunchIntentForPackage("moe.shizuku.privileged.api");
                if (app != null) startActivity(app);
            } else {
                Shizuku.requestPermission(GRANT);
            }
        } catch (RuntimeException e) {
            warning(R.string.lost);
        }
    }

    private void openGuide() {
        try {
            startActivity(new Intent(Intent.ACTION_VIEW, Uri.parse("https://shizuku.rikka.app/guide/setup/")));
        } catch (ActivityNotFoundException e) {
            warning(R.string.lost);
        }
    }

    private void choose(int kind) {
        try {
            startActivityForResult(new Intent(Intent.ACTION_OPEN_DOCUMENT)
                    .addCategory(Intent.CATEGORY_OPENABLE).setType("*/*"), kind);
        } catch (ActivityNotFoundException e) {
            warning(R.string.no_file);
        }
    }

    @Override protected void onActivityResult(int request, int resultCode, Intent intent) {
        super.onActivityResult(request,resultCode,intent);
        if (resultCode != RESULT_OK || intent == null || intent.getData() == null || RelayService.running) return;
        Uri uri = intent.getData();
        if (!"content".equals(uri.getScheme())) return;
        new Thread(() -> {
            try (InputStream in = getContentResolver().openInputStream(uri)) {
                ByteArrayOutputStream out = new ByteArrayOutputStream();
                byte[] buf = new byte[1024];
                for (int n; in != null && (n = in.read(buf)) != -1;) {
                    if (out.size() + n > 32768) throw new IOException("Oversize file");
                    out.write(buf, 0, n);
                }
                String value = out.toString(StandardCharsets.US_ASCII.name()).trim();
                runOnUiThread(() -> {
                    if (isDestroyed() || RelayService.running) return;
                    warning(0);
                    if (request == DEVICE) {
                        String[] parts = value.split("\\r?\\n", -1);
                        if (parts.length > 2 || !parts[parts.length - 1].matches("[!-~]{32,256}")
                                || (parts.length == 2 && (!parts[0].startsWith("https://") || parts[0].length() > 264))) {
                            warning(R.string.bad_key);
                            return;
                        }
                        protect();
                        if (parts.length == 2) host.setText(parts[0]);
                        key.setText(parts[parts.length - 1]);
                    } else if (request == CERT && value.startsWith("-----BEGIN CERTIFICATE-----")) {
                        ca = value;
                        trust.setText(R.string.custom_ca);
                    } else {
                        warning(request == CERT ? R.string.bad_ca : R.string.bad_key);
                    }
                });
            } catch (IOException | RuntimeException e) {
                runOnUiThread(() -> warning(R.string.no_file));
            }
        }, "wt-file").start();
    }

    private void start() {
        if (RelayService.running) return;
        warning(0);
        if (!RelayService.authorized()) {
            authorize();
            return;
        }
        String value = host.getText().toString().trim().toLowerCase(Locale.ROOT)
                .replace('。', '.').replace('．', '.').replace('：', ':').replace('／', '/');
        if (!value.contains("://")) value = "https://" + value;
        if (value.endsWith("/")) value = value.substring(0, value.length()-1);
        try {
            URI uri = URI.create(value);
            if (!"https".equals(uri.getScheme()) || uri.getHost() == null || uri.getUserInfo() != null
                    || !value.equals("https://" + uri.getRawAuthority()) || value.endsWith(":")
                    || uri.getPort() == 0 || uri.getPort() > 65535) throw new IllegalArgumentException();
            if (uri.getPort() == 443) value = "https://" + uri.getHost();
            host.setText(value);
        } catch (IllegalArgumentException e) {
            findViewById(R.id.hostError).setVisibility(View.VISIBLE);
            host.requestFocus();
            return;
        }
        String secret = key.getText().toString().trim();
        if (!secret.matches("[!-~]{32,256}")) {
            findViewById(R.id.keyError).setVisibility(View.VISIBLE);
            key.requestFocus();
            return;
        }
        if (Build.VERSION.SDK_INT >= 33 && checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) {
            requestPermissions(new String[]{Manifest.permission.POST_NOTIFICATIONS}, NOTIFY);
            return;
        }
        if (Build.VERSION.SDK_INT >= 37 && localAddress(URI.create(value).getHost())
                && checkSelfPermission(Manifest.permission.ACCESS_LOCAL_NETWORK) != PackageManager.PERMISSION_GRANTED) {
            requestPermissions(new String[]{Manifest.permission.ACCESS_LOCAL_NETWORK}, LAN);
            return;
        }
        NotificationManager nm = getSystemService(NotificationManager.class);
        if (!nm.areNotificationsEnabled() || RelayService.channelBlocked(nm)) {
            notificationSettings();
            return;
        }
        startForegroundService(new Intent(this, RelayService.class)
                .putExtra("origin", value).putExtra("key", secret).putExtra("ca", ca));
    }

    // Public cloud relays need no access to nearby devices.
    private static boolean localAddress(String host) {
        if (host.endsWith(".local")) return true;
        String ip = host.replace("[", "").replace("]", "");
        if (!InetAddresses.isNumericAddress(ip)) return false;
        InetAddress address = InetAddresses.parseNumericAddress(ip);
        byte[] bytes = address.getAddress();
        return address.isSiteLocalAddress() || address.isLinkLocalAddress()
                || (bytes.length == 16 && (bytes[0] & 0xfe) == 0xfc);
    }

    private void notificationSettings() {
        warning(R.string.need_notifications);
        NotificationManager nm = getSystemService(NotificationManager.class);
        Intent settings = new Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS)
                .putExtra(Settings.EXTRA_APP_PACKAGE, getPackageName());
        if (nm.areNotificationsEnabled() && RelayService.channelBlocked(nm)) {
            settings.setAction(Settings.ACTION_CHANNEL_NOTIFICATION_SETTINGS);
            settings.putExtra(Settings.EXTRA_CHANNEL_ID, RelayService.CHANNEL);
        }
        new AlertDialog.Builder(this).setMessage(R.string.need_notifications)
                .setPositiveButton(R.string.settings, (d,w) -> startActivity(settings))
                .setNegativeButton(android.R.string.cancel,null).show();
    }

    @Override public void onRequestPermissionsResult(int code, String[] permissions, int[] results) {
        super.onRequestPermissionsResult(code,permissions,results);
        if (code == NOTIFY && results.length > 0) {
            if (results[0] == PackageManager.PERMISSION_GRANTED) start();
            else notificationSettings();
        }
        if (code == LAN && results.length > 0) {
            if (results[0] == PackageManager.PERMISSION_GRANTED) start();
            else warning(R.string.need_lan);
        }
    }
}
