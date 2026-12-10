plugins {
    alias(libs.plugins.android.application) apply false
    alias(libs.plugins.kotlin.jvm) apply false
    alias(libs.plugins.kotlin.serialization) apply false
    alias(libs.plugins.kotlin.compose) apply false
    alias(libs.plugins.ksp) apply false
    alias(libs.plugins.hilt) apply false
    alias(libs.plugins.kover) apply false
}

// ktlint runs as a plain CLI dependency (no third-party Gradle plugin): one
// `ktlintCheck` per module, wired into `check`.
val ktlint: Configuration by configurations.creating {
    attributes {
        attribute(Bundling.BUNDLING_ATTRIBUTE, objects.named(Bundling::class.java, Bundling.EXTERNAL))
        attribute(Usage.USAGE_ATTRIBUTE, objects.named(Usage::class.java, Usage.JAVA_RUNTIME))
        attribute(Category.CATEGORY_ATTRIBUTE, objects.named(Category::class.java, Category.LIBRARY))
        attribute(
            TargetJvmEnvironment.TARGET_JVM_ENVIRONMENT_ATTRIBUTE,
            objects.named(TargetJvmEnvironment::class.java, TargetJvmEnvironment.STANDARD_JVM),
        )
    }
}

dependencies {
    ktlint(libs.ktlint.cli)
}

// Root-level so app/ sources are style-checked even on hosts without the
// Android SDK (where :app is not part of the build).
val ktlintArgs = listOf("core/src/**/*.kt", "app/src/**/*.kt", "**/*.kts", "!**/build/**", "--relative")

tasks.register<JavaExec>("ktlintCheck") {
    group = "verification"
    description = "Checks Kotlin code style with ktlint (core + app)."
    classpath = ktlint
    mainClass.set("com.pinterest.ktlint.Main")
    args(ktlintArgs)
    jvmArgs("--add-opens=java.base/java.lang=ALL-UNNAMED")
}

tasks.register<JavaExec>("ktlintFormat") {
    group = "formatting"
    description = "Fixes Kotlin code style with ktlint (core + app)."
    classpath = ktlint
    mainClass.set("com.pinterest.ktlint.Main")
    args(listOf("-F") + ktlintArgs)
    jvmArgs("--add-opens=java.base/java.lang=ALL-UNNAMED")
}

subprojects {
    plugins.withId("base") {
        tasks.named("check") { dependsOn(rootProject.tasks.named("ktlintCheck")) }
    }
}
