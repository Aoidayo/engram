use tauri::{Manager, WebviewUrl, WebviewWindowBuilder};

#[cfg(target_os = "macos")]
mod core {
    use std::{ffi::CString, path::Path};
    extern "C" {
        fn EngramClientStart(dir: *const std::ffi::c_char) -> std::ffi::c_int;
        fn EngramClientStop();
    }
    pub fn start(dir: &Path) -> Result<u16, std::io::Error> {
        let dir = CString::new(dir.as_os_str().as_encoded_bytes())?;
        let port = unsafe { EngramClientStart(dir.as_ptr()) };
        u16::try_from(port).map_err(|_| std::io::Error::other("Local Engram core failed to start"))
    }
    pub fn stop() {
        unsafe { EngramClientStop() };
    }
}

#[cfg(target_os = "macos")]
pub fn run() {
    let app = tauri::Builder::default()
        .setup(|app| {
            let dir = app.path().app_data_dir()?.join("local");
            let port = core::start(&dir)?;
            let url: tauri::Url = format!("http://127.0.0.1:{port}/decks").parse()?;
            let allowed = url.origin();
            WebviewWindowBuilder::new(app, "session", WebviewUrl::External(url))
                .title("Engram")
                .inner_size(1200.0, 850.0)
                .min_inner_size(420.0, 500.0)
                .disable_drag_drop_handler()
                .initialization_script(
                    "if (window === window.top) window.__ENGRAM_DESKTOP__ = true;",
                )
                .on_navigation(move |target| {
                    target.origin() == allowed || target.as_str() == "about:blank"
                })
                .on_new_window(|_, _| tauri::webview::NewWindowResponse::Deny)
                .build()?;
            Ok(())
        })
        .build(tauri::generate_context!())
        .expect("Unable to start Engram");
    app.run(|_, event| {
        if matches!(event, tauri::RunEvent::Exit) {
            core::stop();
        }
    });
}

#[cfg(not(target_os = "macos"))]
pub fn run() {
    // Other targets will use the same launch contract with platform-specific Go bindings.
    unimplemented!("Native core bindings for this target are not implemented yet");
}
