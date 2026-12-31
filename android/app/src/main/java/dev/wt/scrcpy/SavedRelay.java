package dev.wt.scrcpy;

import android.app.Activity;
import android.content.Context;
import android.content.SharedPreferences;
import android.hardware.biometrics.BiometricManager;
import android.hardware.biometrics.BiometricPrompt;
import android.os.CancellationSignal;
import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyProperties;
import android.util.Base64;

import java.nio.charset.StandardCharsets;
import java.security.KeyStore;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.function.Consumer;
import javax.crypto.Cipher;
import javax.crypto.KeyGenerator;
import javax.crypto.spec.GCMParameterSpec;

// One opt-in relay per installation. The host is visible before unlocking
// and authenticated with the secret, so a saved key cannot be redirected.
final class SavedRelay {
    private static final String ALIAS = "wt-scrcpy.relay";
    private static final String STORE = "AndroidKeyStore";
    private static final int AUTH = BiometricManager.Authenticators.BIOMETRIC_STRONG
            | BiometricManager.Authenticators.DEVICE_CREDENTIAL;
    private static final ExecutorService worker = Executors.newSingleThreadExecutor();
    private final SharedPreferences record;
    private final Activity activity;
    private CancellationSignal pending;

    SavedRelay(Activity activity) {
        this.activity = activity;
        record = activity.getSharedPreferences(ALIAS, Context.MODE_PRIVATE);
    }

    String origin() {
        return record.getString("origin", "");
    }

    boolean available() {
        BiometricManager biometrics = activity.getSystemService(BiometricManager.class);
        return biometrics != null && biometrics.canAuthenticate(AUTH) == BiometricManager.BIOMETRIC_SUCCESS;
    }

    void cancel() {
        if (pending != null) pending.cancel();
        pending = null;
    }

    private static KeyStore store() throws Exception {
        KeyStore store = KeyStore.getInstance(STORE);
        store.load(null);
        return store;
    }

    private Cipher prepare(boolean save) throws Exception {
        Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
        if (save) {
            KeyGenerator generator = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, STORE);
            generator.init(new KeyGenParameterSpec.Builder(ALIAS, KeyProperties.PURPOSE_ENCRYPT | KeyProperties.PURPOSE_DECRYPT)
                    .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                    .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                    .setUserAuthenticationRequired(true)
                    .setUserAuthenticationParameters(0, KeyProperties.AUTH_BIOMETRIC_STRONG | KeyProperties.AUTH_DEVICE_CREDENTIAL)
                    .build());
            cipher.init(Cipher.ENCRYPT_MODE, generator.generateKey());
        } else {
            byte[] iv = Base64.decode(record.getString("iv", ""), Base64.NO_WRAP);
            cipher.init(Cipher.DECRYPT_MODE, store().getKey(ALIAS, null), new GCMParameterSpec(128, iv));
        }
        return cipher;
    }

    private String[] finish(Cipher cipher, String origin, String[] setup) throws Exception {
        cipher.updateAAD(origin.getBytes(StandardCharsets.UTF_8));
        if (setup == null) {
            byte[] data = Base64.decode(record.getString("sealed", ""), Base64.NO_WRAP);
            String[] parts = new String(cipher.doFinal(data), StandardCharsets.UTF_8).split("\n", 2);
            if (parts.length != 2 || !RelaySetup.validKey(parts[0])) return null;
            return parts;
        }
        byte[] data = cipher.doFinal((setup[0] + "\n" + setup[1]).getBytes(StandardCharsets.UTF_8));
        boolean stored = record.edit().putString("origin", origin)
                .putString("iv", Base64.encodeToString(cipher.getIV(), Base64.NO_WRAP))
                .putString("sealed", Base64.encodeToString(data, Base64.NO_WRAP)).commit();
        return stored ? setup : null;
    }

    private void deliver(CancellationSignal signal, Consumer<String[]> result, String[] setup) {
        activity.runOnUiThread(() -> {
            if (pending != signal || activity.isFinishing() || activity.isDestroyed()) return;
            pending = null;
            result.accept(setup);
        });
    }

    // Keystore work can involve a secure processor. Only present the prompt
    // and consume the final decision on the activity's main thread.
    void verify(String origin, String[] setup, Consumer<String[]> result) {
        if (pending != null) return;
        CancellationSignal signal = pending = new CancellationSignal();
        worker.execute(() -> {
            try {
                Cipher cipher = prepare(setup != null);
                activity.runOnUiThread(() -> {
                    if (signal.isCanceled() || activity.isFinishing() || activity.isDestroyed()) return;
                    try {
                        BiometricPrompt prompt = new BiometricPrompt.Builder(activity)
                                .setTitle(activity.getString(setup == null ? R.string.unlock : R.string.save_and_connect))
                                .setSubtitle(origin).setAllowedAuthenticators(AUTH).build();
                        prompt.authenticate(new BiometricPrompt.CryptoObject(cipher), signal, worker,
                                new BiometricPrompt.AuthenticationCallback() {
                            @Override public void onAuthenticationError(int code, CharSequence message) {
                                deliver(signal, result, null);
                            }

                            @Override public void onAuthenticationSucceeded(BiometricPrompt.AuthenticationResult auth) {
                                if (signal.isCanceled()) return;
                                try {
                                    deliver(signal, result, finish(auth.getCryptoObject().getCipher(), origin, setup));
                                } catch (Exception e) {
                                    deliver(signal, result, null);
                                }
                            }
                        });
                    } catch (RuntimeException e) {
                        deliver(signal, result, null);
                    }
                });
            } catch (Exception e) {
                deliver(signal, result, null);
            }
        });
    }

    void remove(Consumer<Boolean> result) {
        cancel();
        worker.execute(() -> {
            boolean ok;
            try {
                store().deleteEntry(ALIAS);
                ok = record.edit().clear().commit();
            } catch (Exception e) {
                ok = false;
            }
            boolean removed = ok;
            activity.runOnUiThread(() -> {
                if (!activity.isFinishing() && !activity.isDestroyed()) result.accept(removed);
            });
        });
    }
}
