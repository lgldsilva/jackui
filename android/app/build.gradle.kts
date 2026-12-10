import org.jetbrains.kotlin.gradle.dsl.JvmTarget

plugins {
    alias(libs.plugins.android.application)
    alias(libs.plugins.kotlin.compose)
    alias(libs.plugins.ksp)
    alias(libs.plugins.hilt)
}

// AGP 9 compiles Kotlin itself (built-in Kotlin); the KGP version comes from
// the root `kotlin-jvm` declaration in libs.versions.toml.

android {
    namespace = "io.github.lgldsilva.jackui.tv"
    // Current AndroidX (activity 1.13, lifecycle 2.11, hilt 1.4, Compose 1.13)
    // and Coil 3.7 require API 37.1+; built against SDK package android-37.2.
    compileSdk {
        version = release(37) { minorApiLevel = 2 }
    }

    defaultConfig {
        applicationId = "io.github.lgldsilva.jackui.tv"
        minSdk = 26
        targetSdk = 36
        versionCode = 3
        versionName = "0.3.0-slice3"
    }

    buildTypes {
        release {
            // R8 shrinking + obfuscation; libraries (OkHttp, Hilt, Coil, Compose)
            // ship their own consumer keep rules.
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"), "proguard-rules.pro")
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    buildFeatures {
        compose = true
        buildConfig = true
    }

    testOptions {
        // Compose UI tests run on the JVM through Robolectric (no emulator in CI).
        unitTests.isIncludeAndroidResources = true
    }

    lint {
        abortOnError = true
        warningsAsErrors = false
        disable += setOf("GradleDependency", "NewerVersionAvailable", "AndroidGradlePluginVersion", "OldTargetApi")
    }
}

kotlin {
    compilerOptions {
        jvmTarget.set(JvmTarget.JVM_17)
    }
}

dependencies {
    implementation(project(":core"))

    implementation(libs.kotlinx.coroutines.android)
    implementation(libs.androidx.core.ktx)
    implementation(libs.androidx.activity.compose)
    implementation(libs.androidx.lifecycle.viewmodel.compose)
    implementation(libs.androidx.lifecycle.runtime.compose)
    implementation(libs.androidx.datastore.preferences)
    implementation(libs.androidx.hilt.lifecycle.compose)

    implementation(platform(libs.compose.bom))
    implementation(libs.compose.ui)
    implementation(libs.compose.foundation)
    implementation(libs.compose.ui.tooling.preview)
    implementation(libs.tv.material)

    implementation(libs.hilt.android)
    ksp(libs.hilt.compiler)

    implementation(libs.coil.compose)
    implementation(libs.coil.okhttp)

    implementation(libs.media3.exoplayer)
    implementation(libs.media3.exoplayer.hls)
    implementation(libs.media3.datasource.okhttp)
    implementation(libs.media3.ui)
    implementation(libs.media3.session)

    // Optional software decoders for DTS / TrueHD / AC3 on TVs without them
    // (README → "ffmpeg audio decoders"): `-Pjackui.ffmpegAar=/path/lib-decoder-ffmpeg-release.aar`.
    // Media3 does not publish this module to Maven (it is built from source with
    // the NDK); without the property the app runs exactly as before and those
    // tracks are transcoded by the server.
    providers.gradleProperty("jackui.ffmpegAar").orNull?.let { implementation(files(it)) }

    testImplementation(libs.junit)
    testImplementation(libs.robolectric)
    testImplementation(libs.androidx.test.ext.junit)
    testImplementation(platform(libs.compose.bom))
    testImplementation(libs.compose.ui.test.junit4)
    debugImplementation(libs.compose.ui.test.manifest)
}
