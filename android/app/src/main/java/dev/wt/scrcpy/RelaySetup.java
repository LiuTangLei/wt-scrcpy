package dev.wt.scrcpy;

import java.net.URI;
import java.util.Locale;

final class RelaySetup {
    private RelaySetup() {}

    // Manual input may omit HTTPS and include a trailing slash. Files
    // must use exactly the origin written by -init-relay.
    static String endpoint(String input) {
        String value = input.trim().toLowerCase(Locale.ROOT)
                .replace('。', '.').replace('．', '.').replace('：', ':').replace('／', '/');
        if (!value.contains("://")) value = "https://" + value;
        if (value.endsWith("/")) value = value.substring(0, value.length()-1);
        URI uri = URI.create(value);
        String host = uri.getHost();
        int port = uri.getPort();
        if (host == null || host.isEmpty() || host.length() > 253 || host.endsWith(".")
                || host.contains("%") || port == 0 || port > 65535
                || !value.equals("https://" + host + (port < 0 ? "" : ":" + port)))
            throw new IllegalArgumentException();
        if (!host.startsWith("[")) {
            for (String label : host.split("\\.", -1)) {
                if (!label.matches("[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?"))
                    throw new IllegalArgumentException();
            }
        }
        return port == 443 ? "https://" + host : value;
    }

    static boolean validKey(String value) {
        return value.matches("[!-~]{32,256}");
    }

    static String[] device(String file) {
        String text = file.replace("\r\n", "\n");
        if (text.endsWith("\n")) text = text.substring(0, text.length()-1);
        String[] parts = text.split("\n", -1);
        if (parts.length != 2 || !parts[0].equals(endpoint(parts[0])) || !validKey(parts[1]))
            throw new IllegalArgumentException();
        return parts;
    }
}
