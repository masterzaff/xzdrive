// Kotlin is built into AGP 9; declaring the Compose and serialization
// plugins here also pins the Kotlin version they all use.
plugins {
    alias(libs.plugins.android.application) apply false
    alias(libs.plugins.kotlin.compose) apply false
    alias(libs.plugins.kotlin.serialization) apply false
}
