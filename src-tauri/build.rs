fn main() {
    tauri_build::build();
    repair_gnu_windows_resource();
    println!("cargo:rerun-if-env-changed=ENGRAM_CORE_LIB");
    let os = std::env::var("CARGO_CFG_TARGET_OS").unwrap();
    if matches!(os.as_str(), "macos" | "ios" | "windows") {
        let path = std::env::var("ENGRAM_CORE_LIB").unwrap_or_else(|_| {
            assert_eq!(os, "ios", "Build the Go archive first");
            let target = std::env::var("TARGET").unwrap();
            let sdk = if target.ends_with("-sim") {
                "iphonesimulator"
            } else {
                "iphoneos"
            };
            format!("{}/../tmp/client-ios/{sdk}", env!("CARGO_MANIFEST_DIR"))
        });
        println!("cargo:rerun-if-changed={path}/libengram.a");
        println!("cargo:rustc-link-search=native={path}");
        println!("cargo:rustc-link-lib=static=engram");
        if matches!(os.as_str(), "macos" | "ios") {
            // Go HTTPS certificate verification uses SecTrust, not keychain credential storage.
            println!("cargo:rustc-link-lib=framework=Security");
            println!("cargo:rustc-link-lib=resolv");
        } else {
            // The Go archive uses the Windows networking and crypto APIs when linked by the
            // GNU toolchain. Keep these explicit so the same archive works for a clean build.
            for library in ["ws2_32", "userenv", "bcrypt", "advapi32", "crypt32", "iphlpapi", "ntdll"] {
                println!("cargo:rustc-link-lib=dylib={library}");
            }
        }
    }
}

// tauri-winres emits a library in the native Windows archive format. The GNU
// target needs the same resource compiled as a GNU archive, otherwise ld
// rejects the resource before it links the application.
fn repair_gnu_windows_resource() {
    let is_gnu_windows = std::env::var("CARGO_CFG_TARGET_OS").as_deref() == Ok("windows")
        && std::env::var("CARGO_CFG_TARGET_ENV").as_deref() == Ok("gnu");
    if !is_gnu_windows {
        return;
    }
    let out = std::path::PathBuf::from(std::env::var_os("OUT_DIR").expect("OUT_DIR is set"));
    let rc = out.join("resource.rc");
    let object = out.join("resource.o");
    let archive = out.join("resource.lib");
    let status = std::process::Command::new("windres")
        .args(["--input-format=rc", "--output-format=coff"])
        .arg(&rc)
        .arg(&object)
        .status()
        .expect("windres is required for the Windows GNU target");
    assert!(status.success(), "windres failed to compile the Windows resource");
    let _ = std::fs::remove_file(&archive);
    let status = std::process::Command::new("ar")
        .args(["crs"])
        .arg(&archive)
        .arg(&object)
        .status()
        .expect("ar is required for the Windows GNU target");
    assert!(status.success(), "ar failed to package the Windows resource");
}
