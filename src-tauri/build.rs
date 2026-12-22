fn main() {
    tauri_build::build();
    println!("cargo:rerun-if-env-changed=ENGRAM_CORE_LIB");
    let os = std::env::var("CARGO_CFG_TARGET_OS").unwrap();
    if matches!(os.as_str(), "macos" | "ios") {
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
        // Go HTTPS certificate verification uses SecTrust, not keychain credential storage.
        println!("cargo:rustc-link-lib=framework=Security");
        println!("cargo:rustc-link-lib=resolv");
    }
}
