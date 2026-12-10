import org.gradle.api.tasks.JavaExec
import org.gradle.api.tasks.compile.JavaCompile
import org.gradle.api.tasks.Sync
import org.gradle.api.attributes.Bundling
import org.gradle.api.attributes.Category
import org.gradle.api.attributes.LibraryElements
import org.gradle.api.attributes.Usage
import org.gradle.api.attributes.java.TargetJvmEnvironment
import java.net.URI
import java.nio.file.AtomicMoveNotSupportedException
import java.nio.file.Files
import java.nio.file.StandardCopyOption
import java.security.MessageDigest
import java.util.zip.ZipFile

plugins {
    base
    java
}

val fopVersion = "2.11"
val saxonVersion = "12.9"
val schXsltVersion = "1.10.1"
val epubCheckVersion = "5.3.0"
val msvVersion = "2022.7"
val bitsVersion = "2.2"
val caddyVersion = "2.11.9"
val caddyChecksumsSha256 = "e4e1e43b78299733b19b8aeab8abebcf57aef4f5dae617be125016f9e4e0299f"
val bitsArchiveBaseName = "BITS-2-2-DTD"
val bitsArchiveUrl = URI(
    "https://public.nlm.nih.gov/projects/jats/extensions/bits/$bitsVersion/$bitsArchiveBaseName.zip",
)
val bitsArchiveSha256 = "0e38f22e2b7dfab6751b8cc6ba0b2f7f9a7639b4e2c9e0c68e8eae295c9493c2"

fun sha256(file: File): String = MessageDigest.getInstance("SHA-256")
    .digest(file.readBytes())
    .joinToString("") { "%02x".format(it.toInt() and 0xff) }

fun sha512(file: File): String = MessageDigest.getInstance("SHA-512")
    .digest(file.readBytes())
    .joinToString("") { "%02x".format(it.toInt() and 0xff) }

val detectedOS = when {
    System.getProperty("os.name").startsWith("Windows") -> "windows"
    System.getProperty("os.name").startsWith("Mac") -> "mac"
    System.getProperty("os.name").startsWith("Linux") -> "linux"
    else -> error("Caddy is not staged for ${System.getProperty("os.name")}")
}
val detectedArch = when (System.getProperty("os.arch").lowercase()) {
    "amd64", "x86_64" -> "amd64"
    "aarch64", "arm64" -> "arm64"
    else -> error("Caddy is not staged for architecture ${System.getProperty("os.arch")}")
}
val caddyOS = providers.gradleProperty("caddyOs").orElse(detectedOS).get().let {
    if (it == "darwin") "mac" else it
}
require(caddyOS in setOf("windows", "linux", "mac")) { "Unsupported Caddy target OS: $caddyOS" }
val caddyArch = providers.gradleProperty("caddyArch").orElse(detectedArch).get()
require(caddyArch in setOf("amd64", "arm64")) { "Unsupported Caddy target architecture: $caddyArch" }
val caddyArchiveExtension = if (caddyOS == "windows") "zip" else "tar.gz"
val caddyArchiveName = "caddy_${caddyVersion}_${caddyOS}_${caddyArch}.$caddyArchiveExtension"
val caddyReleaseBase = URI("https://github.com/caddyserver/caddy/releases/download/v$caddyVersion/")
val caddyDownloadDirectory = layout.buildDirectory.dir("downloads/caddy-$caddyVersion")
val caddyChecksums = caddyDownloadDirectory.map { it.file("caddy_${caddyVersion}_checksums.txt") }
val caddyArchive = caddyDownloadDirectory.map { it.file(caddyArchiveName) }

fun downloadVerified(url: URI, destination: File, expectedSha256: String) {
    destination.parentFile.mkdirs()
    val temporary = destination.resolveSibling("${destination.name}.part")
    try {
        val connection = url.toURL().openConnection().apply {
            connectTimeout = 30_000
            readTimeout = 120_000
        }
        connection.getInputStream().use { input ->
            Files.copy(input, temporary.toPath(), StandardCopyOption.REPLACE_EXISTING)
        }
        val actual = sha256(temporary)
        require(actual == expectedSha256) {
            "Checksum mismatch for ${destination.name}: expected $expectedSha256, got $actual"
        }
        Files.move(temporary.toPath(), destination.toPath(), StandardCopyOption.REPLACE_EXISTING)
    } finally {
        Files.deleteIfExists(temporary.toPath())
    }
}

fun downloadVerifiedSha512(url: URI, destination: File, expectedSha512: String) {
    destination.parentFile.mkdirs()
    val temporary = destination.resolveSibling("${destination.name}.part")
    try {
        val connection = url.toURL().openConnection().apply {
            connectTimeout = 30_000
            readTimeout = 120_000
        }
        connection.getInputStream().use { input ->
            Files.copy(input, temporary.toPath(), StandardCopyOption.REPLACE_EXISTING)
        }
        val actual = sha512(temporary)
        require(actual == expectedSha512) {
            "Checksum mismatch for ${destination.name}: expected $expectedSha512, got $actual"
        }
        Files.move(temporary.toPath(), destination.toPath(), StandardCopyOption.REPLACE_EXISTING)
    } finally {
        Files.deleteIfExists(temporary.toPath())
    }
}

val downloadCaddyChecksums = tasks.register("downloadCaddyChecksums") {
    group = "distribution"
    description = "Downloads and verifies the signed-release checksum manifest for Caddy $caddyVersion."
    inputs.property("version", caddyVersion)
    inputs.property("sha256", caddyChecksumsSha256)
    outputs.file(caddyChecksums)
    doLast {
        val destination = caddyChecksums.get().asFile
        if (!destination.isFile || sha256(destination) != caddyChecksumsSha256) {
            downloadVerified(
                caddyReleaseBase.resolve("caddy_${caddyVersion}_checksums.txt"),
                destination,
                caddyChecksumsSha256,
            )
        }
    }
}

val downloadCaddy = tasks.register("downloadCaddy") {
    group = "distribution"
    description = "Downloads the native Caddy $caddyVersion archive and verifies it against the pinned manifest."
    dependsOn(downloadCaddyChecksums)
    inputs.file(caddyChecksums)
    inputs.property("archive", caddyArchiveName)
    outputs.file(caddyArchive)
    doLast {
        val checksumLine = caddyChecksums.get().asFile.readLines()
            .map(String::trim)
            .firstOrNull { it.endsWith("  $caddyArchiveName") }
            ?: error("No checksum for $caddyArchiveName in the verified Caddy manifest")
        val expected = checksumLine.substringBefore(' ')
        require(expected.matches(Regex("[0-9a-f]{128}"))) { "Invalid checksum entry for $caddyArchiveName" }
        val destination = caddyArchive.get().asFile
        if (!destination.isFile || sha512(destination) != expected) {
            downloadVerifiedSha512(caddyReleaseBase.resolve(caddyArchiveName), destination, expected)
        }
    }
}

tasks.register<Sync>("syncCaddy") {
    group = "distribution"
    description = "Stages the verified native Caddy executable and its license."
    dependsOn(downloadCaddy)
    val archiveTree = caddyArchive.map {
        if (caddyArchiveExtension == "zip") zipTree(it.asFile) else tarTree(resources.gzip(it.asFile))
    }
    from(archiveTree) {
        include("caddy", "caddy.exe", "LICENSE")
    }
    into(layout.buildDirectory.dir("stage/caddy"))
    doLast {
        val executable = destinationDir.resolve(if (caddyOS == "windows") "caddy.exe" else "caddy")
        require(executable.isFile) { "Caddy executable was not extracted: $executable" }
        if (caddyOS != "windows") {
            require(executable.setExecutable(true, false)) { "Caddy executable bit could not be set: $executable" }
        }
    }
}

val runtimeLibs = configurations.create("runtimeLibs") {
    description = "JARs required to run FOP, Saxon HE, SchXslt, EPUBCheck, and XML validation"
    isCanBeConsumed = false
    isCanBeResolved = true
    attributes {
        attribute(Usage.USAGE_ATTRIBUTE, objects.named(Usage.JAVA_RUNTIME))
        attribute(Category.CATEGORY_ATTRIBUTE, objects.named(Category.LIBRARY))
        attribute(LibraryElements.LIBRARY_ELEMENTS_ATTRIBUTE, objects.named(LibraryElements.JAR))
        attribute(Bundling.BUNDLING_ATTRIBUTE, objects.named(Bundling.EXTERNAL))
        attribute(
            TargetJvmEnvironment.TARGET_JVM_ENVIRONMENT_ATTRIBUTE,
            objects.named(TargetJvmEnvironment.STANDARD_JVM),
        )
    }
}

dependencies {
    runtimeLibs("org.apache.xmlgraphics:fop:$fopVersion")
    runtimeLibs("net.sf.offo:fop-hyph:2.0")
    runtimeLibs("net.sf.saxon:Saxon-HE:$saxonVersion")
    runtimeLibs("name.dmaus.schxslt:cli:$schXsltVersion") {
        exclude(group = "org.slf4j", module = "slf4j-nop")
    }
    runtimeLibs("net.java.dev.msv:msv-core:$msvVersion")
    runtimeLibs("org.w3c:epubcheck:$epubCheckVersion") {
        exclude(group = "org.slf4j", module = "slf4j-nop")
    }
    // EPUBCheck otherwise contributes slf4j-nop, which silently discards all
    // FOP page, image and warning messages needed by the GUI build log.
    runtimeLibs("org.slf4j:slf4j-simple:1.7.36")
}

dependencyLocking {
    lockAllConfigurations()
}

val syncRuntimeLibs = tasks.register<Sync>("syncRuntimeLibs") {
    group = "distribution"
    description = "Synchronizes all Java runtime JARs into build/stage/lib."
    from(runtimeLibs)
    from(tasks.named("jar"))
    into(layout.buildDirectory.dir("stage/lib"))
}

tasks.named<JavaCompile>("compileJava") {
    classpath = runtimeLibs
    options.encoding = "UTF-8"
}

tasks.named<Jar>("jar") {
    archiveFileName.set("oa-tool-adapter.jar")
}

fun registerVersionTask(
    taskName: String,
    toolName: String,
    mainClassName: String,
    arguments: List<String>,
) = tasks.register<JavaExec>(taskName) {
    group = "verification"
    description = "Prints the $toolName version."
    dependsOn(syncRuntimeLibs)
    classpath = fileTree(layout.buildDirectory.dir("stage/lib")) {
        include("*.jar")
    }
    mainClass.set(mainClassName)
    args(arguments)
}

val fopVersionTask = registerVersionTask(
    taskName = "fopVersion",
    toolName = "Apache FOP",
    mainClassName = "org.apache.fop.cli.Main",
    arguments = listOf("-version"),
)

val saxonVersionTask = registerVersionTask(
    taskName = "saxonVersion",
    toolName = "Saxon HE",
    mainClassName = "net.sf.saxon.Version",
    arguments = emptyList(),
)

val epubCheckVersionTask = registerVersionTask(
    taskName = "epubCheckVersion",
    toolName = "EPUBCheck",
    mainClassName = "com.adobe.epubcheck.tool.Checker",
    arguments = listOf("--version"),
)

tasks.register("verifyToolVersions") {
    group = "verification"
    description = "Runs the version command for all staged Java tools."
    dependsOn(fopVersionTask, saxonVersionTask, epubCheckVersionTask)
}

val bitsArchive = layout.buildDirectory.file("downloads/$bitsArchiveBaseName.zip")

val downloadBitsDtd = tasks.register("downloadBitsDtd") {
    group = "distribution"
    description = "Downloads the official BITS $bitsVersion DTD archive from the NLM."
    inputs.property("sourceUrl", bitsArchiveUrl.toString())
    inputs.property("sha256", bitsArchiveSha256)
    outputs.file(bitsArchive)

    doLast {
        val destination = bitsArchive.get().asFile
        destination.parentFile.mkdirs()
        val temporary = destination.resolveSibling("${destination.name}.part")

        try {
            val connection = bitsArchiveUrl.toURL().openConnection().apply {
                connectTimeout = 30_000
                readTimeout = 60_000
            }
            connection.getInputStream().use { input ->
                Files.copy(input, temporary.toPath(), StandardCopyOption.REPLACE_EXISTING)
            }
            val actualSha256 = MessageDigest.getInstance("SHA-256")
                .digest(temporary.readBytes())
                .joinToString("") { "%02x".format(it.toInt() and 0xff) }
            require(actualSha256 == bitsArchiveSha256) {
                "BITS archive checksum mismatch: expected $bitsArchiveSha256, got $actualSha256"
            }
            ZipFile(temporary).use { archive ->
                require(
                    archive.entries().asSequence().any {
                        it.name.substringAfterLast('/') == "BITS-book2-2.dtd"
                    },
                ) { "The downloaded archive does not contain BITS-book2-2.dtd" }
            }
            try {
                Files.move(
                    temporary.toPath(),
                    destination.toPath(),
                    StandardCopyOption.ATOMIC_MOVE,
                    StandardCopyOption.REPLACE_EXISTING,
                )
            } catch (_: AtomicMoveNotSupportedException) {
                Files.move(
                    temporary.toPath(),
                    destination.toPath(),
                    StandardCopyOption.REPLACE_EXISTING,
                )
            }
        } finally {
            Files.deleteIfExists(temporary.toPath())
        }
    }
}

tasks.register<Sync>("syncBitsDtd") {
    group = "distribution"
    description = "Downloads and extracts the BITS $bitsVersion DTD into Schema/$bitsArchiveBaseName."
    dependsOn(downloadBitsDtd)
    from(bitsArchive.map { zipTree(it.asFile) })
    into(rootProject.layout.projectDirectory.dir("../Schema/$bitsArchiveBaseName"))
    includeEmptyDirs = false

    // Accept archives both with and without a single top-level directory.
    eachFile {
        val archivePrefix = "$bitsArchiveBaseName/"
        if (path.startsWith(archivePrefix)) {
            path = path.removePrefix(archivePrefix)
        }
    }

    doLast {
        val entryPoint = rootProject.file("../Schema/$bitsArchiveBaseName/BITS-book2-2.dtd")
        require(entryPoint.isFile) { "BITS DTD entry point was not extracted: $entryPoint" }
        logger.lifecycle("BITS $bitsVersion DTD: ${entryPoint.parentFile}")
    }
}

val runtimeModulesFile = layout.buildDirectory.file("stage/runtime-modules.txt")

tasks.register<Exec>("analyzeRuntimeModules") {
    group = "distribution"
    description = "Uses jdeps to determine the Java modules referenced by all runtime JARs."
    dependsOn(syncRuntimeLibs)
    inputs.files(runtimeLibs)
    outputs.file(runtimeModulesFile)

    doFirst {
        val executable = file(
            "${System.getProperty("java.home")}/bin/jdeps${if (System.getProperty("os.name").startsWith("Windows")) ".exe" else ""}",
        )
        require(executable.isFile) { "jdeps not found in the Gradle JDK: $executable" }
        val destination = runtimeModulesFile.get().asFile
        destination.parentFile.mkdirs()
        standardOutput = destination.outputStream()
        commandLine(
            executable,
            "--ignore-missing-deps",
            "--multi-release",
            "base",
            "--print-module-deps",
            *runtimeLibs.files.sortedBy { it.name }.toTypedArray(),
        )
    }
    doLast {
        val destination = runtimeModulesFile.get().asFile
        val modules = destination.readLines()
            .map(String::trim)
            .lastOrNull { it.matches(Regex("[a-zA-Z0-9.,]+")) }
            ?: error("jdeps did not report Java modules")
        destination.writeText(modules + "\n")
        logger.lifecycle("jdeps modules: $modules")
    }
}

tasks.register<Exec>("jlinkRuntime") {
    group = "distribution"
    description = "Creates the minimal native Java runtime in build/stage/runtime."
    dependsOn("analyzeRuntimeModules")
    inputs.file(runtimeModulesFile)
    outputs.dir(layout.buildDirectory.dir("stage/runtime"))

    doFirst {
        val suffix = if (System.getProperty("os.name").startsWith("Windows")) ".exe" else ""
        val executable = file("${System.getProperty("java.home")}/bin/jlink$suffix")
        require(executable.isFile) { "jlink not found in the Gradle JDK: $executable" }

        // jdeps cannot see reflection and service-provider loading. These
        // modules cover FOP font/image codecs, Saxon XML handling and HTTPS.
        val dynamicModules = setOf(
            "java.logging",
            "java.management",
            "java.naming",
            "java.net.http",
            "java.xml",
            "jdk.crypto.ec",
            "jdk.xml.dom",
        )
        val detected = runtimeModulesFile.get().asFile.readText().trim()
            .split(",")
            .filter(String::isNotBlank)
        val modules = (detected + dynamicModules).toSortedSet().joinToString(",")
        val destination = layout.buildDirectory.dir("stage/runtime").get().asFile
        delete(destination)
        commandLine(
            executable,
            "--add-modules",
            modules,
            "--bind-services",
            "--no-header-files",
            "--no-man-pages",
            "--strip-debug",
            "--compress=zip-6",
            "--output",
            destination,
        )
        logger.lifecycle("jlink modules: $modules")
    }
}
