plugins {
    alias(libs.plugins.android.application)
    alias(libs.plugins.kotlin.android)
}

android {
    namespace = "com.msitools.anyconnectmobile"
    compileSdk = 35

    defaultConfig {
        applicationId = "com.msitools.anyconnectmobile"
        // 域名分流依赖 Android 10 的 DnsResolver；更低的系统装上也永远连不上。
        minSdk = 29
        targetSdk = 35
        versionCode = 24
        versionName = "0.4.1"
        testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"
    }
    buildTypes {
        release {
            // 沿用已安装版本的 debug 证书，才能覆盖升级；换证书会让用户必须先卸载。
            signingConfig = signingConfigs.getByName("debug")
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"), "proguard-rules.pro")
            // 手机都是 arm64；x86_64 只给模拟器测试用，留在 debug 包里。
            ndk { abiFilters += "arm64-v8a" }
        }
    }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    kotlinOptions {
        jvmTarget = "17"
    }
}

dependencies {
    testImplementation(libs.junit)
    androidTestImplementation(libs.androidx.junit)
    androidTestImplementation(libs.androidx.runner)
}
