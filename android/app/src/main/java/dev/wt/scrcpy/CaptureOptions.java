package dev.wt.scrcpy;

final class CaptureOptions {
    private CaptureOptions() {}

    // Enforce the exact public scrcpy options at the privilege boundary.
    static boolean valid(String[] o) {
        return o != null && o.length == 11 && "log_level=warn".equals(o[0])
                && o[1].matches("audio=(true|false)") && "clipboard_autosync=false".equals(o[2])
                && "audio_codec=aac".equals(o[3]) && "audio_codec_options=priority=0".equals(o[4])
                && o[5].matches("video_codec=(h264|h265|av1)")
                && o[6].matches("video_encoder=[a-zA-Z0-9_.-]{1,256}")
                && o[7].matches("video_codec_options=i-frame-interval:float=0\\.25,frame-rate=(60|120),max-bframes=0")
                && o[8].matches("max_fps=(60|120)")
                && (o[9].matches("max_size=(1024|1600|2160)")
                    || "max_fps=120".equals(o[8]) && "video_bit_rate=3000000".equals(o[10])
                    && ("video_codec=h265".equals(o[5]) && "max_size=512".equals(o[9])
                    || "video_codec=av1".equals(o[5]) && "max_size=640".equals(o[9])))
                && o[10].matches("video_bit_rate=(2000000|3000000|4000000|6000000|12000000|18000000)");
    }
}
