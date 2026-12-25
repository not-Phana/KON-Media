# Keep youtubedl-android and ffmpeg classes
-keep class com.yausername.** { *; }
-dontwarn com.yausername.**

# Keep Jackson annotations/databind used by youtubedl-android
-keep class com.fasterxml.jackson.** { *; }
-dontwarn com.fasterxml.jackson.**

# Keep Apache Commons IO used by youtubedl-android
-keep class org.apache.commons.io.** { *; }
-dontwarn org.apache.commons.io.**

# Keep app data models
-keep class com.konmedia.app.engine.** { *; }
