// The Kotlin of the native module androidvpn: an Android library, which mygo
// build adds to the app's Gradle build. The build sets its SDK levels, Java
// and Kotlin, and its dependency on MyGo's host library (dev.mygo), which
// brings coroutines: add only what the implementation uses.
plugins {
    id("com.android.library")
    id("org.jetbrains.kotlin.android")
}

android {
    namespace = "nelan.internal.mobile.androidvpn"
    val libs = providers.environmentVariable("NELAN_ANDROID_LIBS").orNull
        ?: error("Build the core and JNI adapter with go run ./mobile/android")
    sourceSets.getByName("main") {
        jniLibs.srcDir(libs)
        providers.environmentVariable("NELAN_ANDROID_ASSETS").orNull?.let { assets.srcDir(it) }
    }
    defaultConfig { consumerProguardFiles("consumer-rules.pro") }
}

dependencies {
    testImplementation("junit:junit:4.13.2")
    testImplementation("org.json:json:20261213")
}
