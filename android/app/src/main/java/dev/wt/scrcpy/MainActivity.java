package dev.wt.scrcpy;

import android.Manifest;
import android.app.Activity;
import android.app.AlertDialog;
import android.app.NotificationManager;
import android.content.ActivityNotFoundException;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.content.res.ColorStateList;
import android.content.res.Configuration;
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
import android.widget.CheckBox;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.TextView;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.net.URI;
import java.net.InetAddress;
import java.nio.charset.StandardCharsets;

import rikka.shizuku.Shizuku;

public final class MainActivity extends Activity {
    private static final int GRANT = 10, NOTIFY = 11, DEVICE = 12, CERT = 13, LAN = 14;
    private EditText host, key;
    private TextView heading, summary, auth, warning;
    private Button toggle, grant, trust, load;
    private boolean imported, startAfterGrant, resumed, manual;
    private SavedRelay saved;
    private CheckBox remember;
    private int fileRequest;
    private String ca = "";

    private final Shizuku.OnBinderReceivedListener connected = this::showPermission;
    private final Shizuku.OnBinderDeadListener died = this::showPermission;
    private final Shizuku.OnRequestPermissionResultListener result = (code, value) -> {
        if (code != GRANT) return;
        showPermission();
        if (!RelayService.authorized()) {
            startAfterGrant = false;
            warning(R.string.lost);
        } else if (startAfterGrant && resumed) {
            start();
        }
    };

    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        getWindow().setDecorFitsSystemWindows(false);
        if (Build.VERSION.SDK_INT >= 33) setRecentsScreenshotEnabled(false);
        setContentView(R.layout.main);
        // Leave room for translated action labels and enlarged system text.
        Configuration config = getResources().getConfiguration();
        if (config.screenWidthDp < 96 + 214 * config.fontScale) {
            for (int id : new int[]{R.id.authRow, R.id.importRow, R.id.pasteRow, R.id.quickActions}) {
                LinearLayout row = findViewById(id);
                row.setOrientation(LinearLayout.VERTICAL);
                LinearLayout.LayoutParams first = (LinearLayout.LayoutParams) row.getChildAt(0).getLayoutParams();
                first.width = LinearLayout.LayoutParams.MATCH_PARENT;
                first.weight = 0;
                row.getChildAt(1).setPaddingRelative(0, 0, 0, 0);
            }
        }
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
        grant.setOnClickListener(v -> authorize(false));
        findViewById(R.id.home).setOnClickListener(v -> startActivity(
                new Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_HOME).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)));
        findViewById(R.id.retry).setOnClickListener(v ->
                startService(new Intent(this, RelayService.class).setAction(RelayService.RETRY)));
        findViewById(R.id.response).setOnClickListener(v -> startActivity(new Intent(this, ResponseActivity.class)));
        saved = new SavedRelay(this);
        remember = findViewById(R.id.remember);
        findViewById(R.id.switchSetup).setOnClickListener(v -> {
            if (manual) clearEditor(true);
            manual = !manual;
            fileRequest++;
            startAfterGrant = false;
            render();
        });
        findViewById(R.id.forget).setOnClickListener(v ->
                new AlertDialog.Builder(this).setMessage(R.string.forget_confirm)
                        .setPositiveButton(R.string.remove_saved, (d,w) -> {
                            setSetupEnabled(false);
                            saved.remove(removed -> {
                                setSetupEnabled(true);
                                if (removed && !manual) clearEditor(true);
                                render();
                                if (!removed) warning(R.string.remove_failed);
                            });
                        }).setNegativeButton(android.R.string.cancel, null).show());
        load = findViewById(R.id.importKey);
        load.setOnClickListener(v -> choose(DEVICE));
        findViewById(R.id.pasteSetup).setOnClickListener(v -> {
            fileRequest++;
            startAfterGrant = false;
            ClipData clip;
            try {
                clip = getSystemService(ClipboardManager.class).getPrimaryClip();
            } catch (RuntimeException e) {
                warning(R.string.bad_setup);
                return;
            }
            pasteSetup(clip);
        });
        if (!RelayService.running && getLastNonConfigurationInstance() instanceof String[] draft) {
            manual = !draft[4].isEmpty();
            if (!draft[1].isEmpty()) protect();
            host.setText(draft[0]);
            key.setText(draft[1]);
            setTrust(draft[2]);
            if (!draft[3].isEmpty()) markImported(true);
        }
        trust.setOnClickListener(v -> {
            if (!ca.isEmpty()) {
                setTrust("");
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

    // Survive a rotation in memory. Never serialize the secret in activity state.
    @Override public Object onRetainNonConfigurationInstance() {
        if (RelayService.running) return null;
        return new String[] {host.getText().toString(), key.getText().toString(), ca, imported ? "1" : "", manual ? "1" : ""};
    }

    @Override protected void onDestroy() {
        saved.cancel();
        super.onDestroy();
    }

    private void setTrust(String value) {
        ca = value;
        boolean pinned = RelaySetup.pinned(ca);
        trust.setVisibility(pinned ? View.GONE : View.VISIBLE);
        trust.setText(ca.isEmpty() ? R.string.system_ca : R.string.custom_ca);
        TextView page = findViewById(R.id.pairedPage);
        page.setText(pinned ? getString(R.string.paired_page, ca.split("\n", 3)[1]) : "");
        page.setVisibility(pinned ? View.VISIBLE : View.GONE);
    }

    private void markImported(boolean ready) {
        imported = ready;
        load.setText(ready ? R.string.loaded : R.string.load_key);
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
                fileRequest++;
                startAfterGrant = false;
                if (imported || field == host && RelaySetup.pinned(ca)) {
                    markImported(false);
                    if (field == host) {
                        setTrust("");
                        key.setText("");
                        warning(R.string.removed);
                    }
                }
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

    @Override protected void onResume() {
        super.onResume();
        resumed = true;
        if (startAfterGrant && RelayService.authorized()) start();
    }

    @Override protected void onPause() {
        resumed = false;
        super.onPause();
    }

    @Override protected void onStop() {
        startAfterGrant = false;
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
        auth.setTextColor(getColor(granted ? R.color.accent : R.color.muted));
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
        if (state == R.string.dns) detail = R.string.dns_body;
        if (state == R.string.occupied) detail = R.string.occupied_body;
        if (live && (state == R.string.reconnecting || state == R.string.unreachable)) {
            int port = URI.create(RelayService.endpoint).getPort();
            summary.setText(getString(R.string.retry_body, port < 0 ? 443 : port));
        } else {
            summary.setText(live ? detail : R.string.idle_body);
        }
        findViewById(R.id.setup).setVisibility(live ? View.GONE : View.VISIBLE);
        findViewById(R.id.live).setVisibility(live ? View.VISIBLE : View.GONE);
        boolean stored = !saved.origin().isEmpty();
        if (!stored || live) manual = false;
        boolean quick = stored && !manual;
        findViewById(R.id.saved).setVisibility(stored ? View.VISIBLE : View.GONE);
        findViewById(R.id.editor).setVisibility(quick ? View.GONE : View.VISIBLE);
        ((TextView) findViewById(R.id.savedHost)).setText(saved.origin());
        ((Button) findViewById(R.id.switchSetup)).setText(quick ? R.string.another : R.string.use_saved);
        remember.setVisibility(!live && !stored && saved.available() ? View.VISIBLE : View.GONE);
        if (remember.getVisibility() != View.VISIBLE) remember.setChecked(false);
        toggle.setText(live ? R.string.stop : quick ? R.string.unlock : R.string.start);
        toggle.setBackgroundTintList(live ? ColorStateList.valueOf(0xFFA73528) : null);
        toggle.setTextColor(getColor(live ? android.R.color.white : R.color.start_text));
        warning(!live && state != R.string.offline ? state : 0);
        if (live) {
            boolean retrying = RelayService.canRetry();
            findViewById(R.id.retry).setVisibility(retrying ? View.VISIBLE : View.GONE);
            findViewById(R.id.home).setVisibility(retrying ? View.GONE : View.VISIBLE);
            boolean active = state == R.string.active;
            boolean waiting = state == R.string.online;
            ((TextView) findViewById(R.id.liveEndpoint)).setText(
                    waiting ? RelayService.browserPage : RelayService.endpoint);
            TextView title = findViewById(R.id.liveHeading);
            title.setText(active ? R.string.sharing_heading : waiting ? R.string.live_heading : R.string.pending_heading);
            title.setTextColor(getColor(active ? R.color.warning : R.color.ink));
            ((TextView) findViewById(R.id.liveBody)).setText(active ? R.string.sharing_body :
                    waiting ? R.string.live_body : R.string.pending_body);
            clearEditor(stored);
        }
    }

    private void clearEditor(boolean clearHost) {
        key.setText("");
        if (clearHost) host.setText("");
        key.clearFocus();
        setTrust("");
        getWindow().clearFlags(WindowManager.LayoutParams.FLAG_SECURE);
        getWindow().getInsetsController().hide(WindowInsets.Type.ime());
    }

    private void setSetupEnabled(boolean enabled) {
        for (int id : new int[]{R.id.toggle, R.id.hostField, R.id.keyField, R.id.trust,
                R.id.importKey, R.id.pasteSetup, R.id.remember, R.id.switchSetup, R.id.forget}) {
            findViewById(id).setEnabled(enabled);
        }
    }

    private void authorize(boolean connect) {
        startAfterGrant = false;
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
                startAfterGrant = connect;
                Shizuku.requestPermission(GRANT);
            }
        } catch (RuntimeException e) {
            startAfterGrant = false;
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
        fileRequest++;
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
        int generation = ++fileRequest;
        new Thread(() -> {
            try (InputStream in = getContentResolver().openInputStream(uri)) {
                ByteArrayOutputStream out = new ByteArrayOutputStream();
                byte[] buf = new byte[1024];
                for (int n; in != null && (n = in.read(buf)) != -1;) {
                    if (out.size() + n > (request == DEVICE ? 2048 : 32768)) throw new IOException("Oversize file");
                    out.write(buf, 0, n);
                }
                String value = out.toString(StandardCharsets.US_ASCII.name());
                runOnUiThread(() -> {
                    if (!canImport(generation)) return;
                    if (request == DEVICE) {
                        importDevice(value);
                    } else if (request == CERT && value.trim().startsWith("-----BEGIN CERTIFICATE-----")) {
                        warning(0);
                        setTrust(value.trim());
                    } else {
                        warning(R.string.bad_ca);
                    }
                });
            } catch (IOException | RuntimeException e) {
                runOnUiThread(() -> {
                    if (canImport(generation)) warning(R.string.no_file);
                });
            }
        }, "wt-file").start();
    }

    private void pasteSetup(ClipData clip) {
        // Only accept text already present in a single item. Never open a clipboard URI.
        CharSequence text = clip != null && clip.getItemCount() == 1 ? clip.getItemAt(0).getText() : null;
        if (text == null || text.length() > 2048) {
            warning(R.string.bad_setup);
            return;
        }
        importDevice(text.toString());
    }

    private void importDevice(String value) {
        String[] parts;
        try {
            parts = RelaySetup.device(value);
        } catch (IllegalArgumentException e) {
            warning(R.string.bad_setup);
            return;
        }
        warning(0);
        protect();
        markImported(false);
        setTrust("");
        host.setText(parts[0]);
        key.setText(parts[1]);
        setTrust(parts[2]);
        markImported(true);
        findViewById(R.id.page).requestFocus();
        getWindow().getInsetsController().hide(WindowInsets.Type.ime());
    }

    private boolean canImport(int generation) {
        return !isDestroyed() && !isFinishing() && !RelayService.running && generation == fileRequest;
    }

    private void start() {
        if (RelayService.running || !toggle.isEnabled()) return;
        warning(0);
        startAfterGrant = false;
        int generation = ++fileRequest;
        boolean quick = !manual && !saved.origin().isEmpty();
        String value;
        try {
            value = RelaySetup.endpoint(quick ? saved.origin() : host.getText().toString());
        } catch (IllegalArgumentException e) {
            findViewById(R.id.hostError).setVisibility(View.VISIBLE);
            host.requestFocus();
            return;
        }
        String secret = key.getText().toString().trim();
        if (!quick && !RelaySetup.validKey(secret)) {
            findViewById(R.id.keyError).setVisibility(View.VISIBLE);
            key.requestFocus();
            return;
        }
        if (!RelayService.authorized()) {
            authorize(true);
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
        if (!quick && !remember.isChecked()) {
            connect(value, secret, ca);
            return;
        }
        setSetupEnabled(false);
        saved.verify(value, quick ? null : new String[] {secret, ca}, setup -> {
            setSetupEnabled(true);
            if (!canImport(generation)) return;
            if (setup == null || !resumed) {
                render();
                warning(R.string.verify_failed);
                return;
            }
            connect(value, setup[0], setup[1]);
        });
    }

    private void connect(String value, String secret, String certificate) {
        startForegroundService(new Intent(this, RelayService.class)
                .putExtra("origin", value).putExtra("key", secret).putExtra("ca", certificate));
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
