pluginManagement {
    repositories {
        google()
        mavenCentral()
        gradlePluginPortal()
    }
}

dependencyResolutionManagement {
    repositoriesMode.set(RepositoriesMode.FAIL_ON_PROJECT_REPOS)
    repositories {
        google()
        mavenCentral()
    }
}

rootProject.name = "jackui-tv"

include(":core")

// :app needs the Android SDK. Hosts without it (e.g. the homelab build box)
// still compile and test every line of :core; CI sets JACKUI_REQUIRE_ANDROID_APP=1
// so a runner that lost its SDK fails loudly instead of silently skipping :app.
val localSdkDir: String? =
    file("local.properties").takeIf { it.isFile }?.let { f ->
        java.util
            .Properties()
            .apply { f.inputStream().use(::load) }
            .getProperty("sdk.dir")
    }
val androidSdk =
    listOfNotNull(localSdkDir, System.getenv("ANDROID_HOME"), System.getenv("ANDROID_SDK_ROOT"))
        .filter { it.isNotBlank() }
        .any { file(it).resolve("platforms").isDirectory }
if (androidSdk) {
    include(":app")
} else if (System.getenv("JACKUI_REQUIRE_ANDROID_APP") == "1") {
    throw GradleException("JACKUI_REQUIRE_ANDROID_APP=1 but no Android SDK was found (ANDROID_HOME/local.properties)")
} else {
    logger.lifecycle("Android SDK not found — building :core only (set ANDROID_HOME to include :app)")
}
