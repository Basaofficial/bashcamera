plugins { id("com.android.application") }

val runNumber = (System.getenv("GITHUB_RUN_NUMBER") ?: "1").toInt()

android {
    namespace = "com.basa.bashcamera"
    compileSdk = 35
    defaultConfig {
        applicationId = "com.basa.bashcamera"
        minSdk = 21
        targetSdk = 34
        versionCode = runNumber
        versionName = "1.0.$runNumber"
    }
    signingConfigs {
        create("bash") {
            storeFile = file("bashcamera.jks")
            storePassword = "bashcamera123"
            keyAlias = "bashcamera"
            keyPassword = "bashcamera123"
        }
    }
    buildTypes {
        release {
            isMinifyEnabled = false
            signingConfig = signingConfigs.getByName("bash")
            ndk { abiFilters += listOf("arm64-v8a", "armeabi-v7a") } // televizori su ARM; x86 treba samo emulatoru
        }
        debug { signingConfig = signingConfigs.getByName("bash") }
    }
    // jezgro (libbashcam.so) je program koji se pokreće, pa mora biti raspakovan na disku
    packaging { jniLibs { useLegacyPackaging = true; keepDebugSymbols += "**/libbashcam.so" } }
    compileOptions { sourceCompatibility = JavaVersion.VERSION_17; targetCompatibility = JavaVersion.VERSION_17 }
    lint { checkReleaseBuilds = false; abortOnError = false }
}
