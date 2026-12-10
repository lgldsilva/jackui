# App-specific R8 rules. Libraries (OkHttp, Hilt/Dagger, Coil, Compose,
# DataStore, zxing) ship consumer rules; :core parses JSON through
# kotlinx.serialization's JsonElement API (no reflection), so nothing to keep yet.

# Optional ffmpeg audio extension (only present with -Pjackui.ffmpegAar): the app
# probes it by reflection (FfmpegDecoders), so keep the probe entry point when
# it is bundled and stay quiet when it is not.
-keep class androidx.media3.decoder.ffmpeg.FfmpegLibrary { public static boolean isAvailable(); public static boolean supportsFormat(java.lang.String); }
-dontwarn androidx.media3.decoder.ffmpeg.**
