fn main() {
    tauri_build::build();
    println!("cargo:rerun-if-env-changed=ENGRAM_CORE_LIB");
    #[cfg(target_os = "macos")]
    {
        let path = std::env::var("ENGRAM_CORE_LIB").expect("Build the Go archive first");
        println!("cargo:rerun-if-changed={path}/libengram.a");
        println!("cargo:rustc-link-search=native={path}");
        println!("cargo:rustc-link-lib=static=engram");
        // Go HTTPS certificate verification uses SecTrust, not keychain credential storage.
        println!("cargo:rustc-link-lib=framework=Security");
        println!("cargo:rustc-link-lib=resolv");
    }
}
