-keep class dev.jdtech.mpv.** { *; }
-keep class org.jellyfin.media3.** { *; }
-keep class com.mooncast.player.** { *; }
-keep class com.mooncast.app.** { *; }

# Media3 loads the FFmpeg renderer reflectively; preserve it and JNI entry points.
-keep class androidx.media3.decoder.ffmpeg.** { *; }
