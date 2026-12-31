package dev.wt.scrcpy;

import java.io.ByteArrayInputStream;
import java.net.URI;
import java.security.GeneralSecurityException;
import java.security.cert.CertificateFactory;
import java.security.cert.X509Certificate;
import java.util.Base64;
import java.util.Locale;

final class RelaySetup {
    private RelaySetup() {}
    private static final String PROXY = "wt-scrcpy proxy";

    static boolean pinned(String trust) {
        return trust.startsWith(PROXY + "\n");
    }

    // Manual input may omit HTTPS and include a trailing slash. Files
    // must use exactly the origin written by -init-relay.
    static String endpoint(String input) {
        String value = input.trim().toLowerCase(Locale.ROOT)
                .replace('。', '.').replace('．', '.').replace('：', ':').replace('／', '/');
        if (value.endsWith("/")) value = value.substring(0, value.length()-1);
        if (!value.contains("://")) {
            if (!value.startsWith("[") && value.indexOf(':') != value.lastIndexOf(':'))
                value = "[" + value + "]";
            value = "https://" + value;
        }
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
        int index = 0;
        String trust = "";
        if (parts.length == 5 && parts[0].equals(PROXY)) {
            if (!parts[1].equals(endpoint(parts[1]))) throw new IllegalArgumentException();
            // This anchor belongs only to the media connection. Never add
            // it to the device trust store or use it for the web page.
            try {
                byte[] der = Base64.getDecoder().decode(parts[2]);
                X509Certificate cert = (X509Certificate) CertificateFactory.getInstance("X.509")
                        .generateCertificate(new ByteArrayInputStream(der));
                if (cert.getBasicConstraints() != 0 || !Base64.getEncoder().encodeToString(cert.getEncoded()).equals(parts[2]))
                    throw new IllegalArgumentException();
                cert.verify(cert.getPublicKey());
            } catch (GeneralSecurityException e) {
                throw new IllegalArgumentException(e);
            }
            trust = PROXY + "\n" + parts[1] + "\n" + parts[2];
            index = 3;
        }
        if (parts.length != index + 2 || !parts[index].equals(endpoint(parts[index])) || !validKey(parts[index+1]))
            throw new IllegalArgumentException();
        return new String[] {parts[index], parts[index+1], trust};
    }
}
