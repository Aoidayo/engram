use tauri::{window::Color, Manager, WebviewUrl, WebviewWindowBuilder};

#[cfg(target_os = "macos")]
use tauri::LogicalPosition;

/// Keeps the native window / WKWebView backdrop in step with the page theme. Without this the
/// newly exposed area during a live resize is painted with the default white WebView backdrop
/// before WebKit has rendered the page for the larger viewport.
///
/// The page side calls `window.__ENGRAM_SET_NATIVE_BACKGROUND__(dark)` from all three theme
/// entry points (theme bootstrap, pwa.js and the Svelte theme module).
#[cfg(target_os = "macos")]
const DESKTOP_INIT_SCRIPT: &str = r##"
(function () {
  if (window !== window.top) return;
  window.__ENGRAM_DESKTOP__ = true;
  window.__ENGRAM_MACOS_TITLEBAR__ = true;

  var DARK_CANVAS = "#09090b";
  var LIGHT_CANVAS = "#f8fafc";
  var LABEL = "session";

  window.__ENGRAM_MACOS_FULLSCREEN__ = false;
  var fullscreenRevision = 0;
  window.__ENGRAM_SET_MACOS_FULLSCREEN__ = function (fullscreen) {
    fullscreenRevision++;
    if (window.__ENGRAM_MACOS_FULLSCREEN__ === fullscreen) return;
    window.__ENGRAM_MACOS_FULLSCREEN__ = fullscreen;
    window.dispatchEvent(new Event("engram:macos-fullscreen"));
  };
  // A reload can happen while the native window is already fullscreen.
  try {
    var internals = window.__TAURI_INTERNALS__;
    var revision = fullscreenRevision;
    Promise.resolve(internals.invoke("plugin:window|is_fullscreen", { label: LABEL })).then(function (fullscreen) {
      if (revision === fullscreenRevision) window.__ENGRAM_SET_MACOS_FULLSCREEN__(fullscreen);
    }).catch(function () {});
  } catch (error) {}

  function setNativeBackground(dark) {
    var internals = window.__TAURI_INTERNALS__;
    if (!internals || typeof internals.invoke !== "function") return Promise.resolve();
    var value = dark ? DARK_CANVAS : LIGHT_CANVAS;
    try {
      return Promise.allSettled([
        internals.invoke("plugin:window|set_background_color", { label: LABEL, value: value }),
        internals.invoke("plugin:webview|set_webview_background_color", { label: LABEL, value: value })
      ]);
    } catch (error) {
      return Promise.resolve();
    }
  }

  window.__ENGRAM_SET_NATIVE_BACKGROUND__ = setNativeBackground;

  // The native window is hidden until the page has loaded and its backdrop is ready.
  // A hidden WKWebView can throttle animation frames, so use a bounded timer as well.
  window.__ENGRAM_SHOW_READY__ = function () {
    var dark = document.documentElement.classList.contains("dark");
    setNativeBackground(dark).then(function () {
      var revealed = false;
      function reveal() {
        if (revealed) return;
        revealed = true;
        window.__TAURI_INTERNALS__.invoke("plugin:window|show", { label: LABEL }).catch(function () {});
      }
      window.requestAnimationFrame(function () { window.requestAnimationFrame(reveal); });
      window.setTimeout(reveal, 120);
    });
  };

  try {
    var stored = localStorage.getItem("engram-theme");
    var dark = stored === "dark" || (stored !== "light" && window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches);
    setNativeBackground(dark);
  } catch (error) {}
})();
"##;

#[cfg(any(target_os = "macos", target_os = "ios", target_os = "windows"))]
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

#[cfg(target_os = "windows")]
const WINDOWS_INIT_SCRIPT: &str = r##"
(function () {
  if (window !== window.top) return;
  window.__ENGRAM_DESKTOP__ = true;
  var DARK_CANVAS = "#09090b";
  var LIGHT_CANVAS = "#f8fafc";
  function setNativeBackground(dark) {
    var internals = window.__TAURI_INTERNALS__;
    if (!internals || typeof internals.invoke !== "function") return Promise.resolve();
    var value = dark ? DARK_CANVAS : LIGHT_CANVAS;
    try {
      return Promise.allSettled([
        internals.invoke("plugin:window|set_background_color", { label: "session", value: value }),
        internals.invoke("plugin:webview|set_webview_background_color", { label: "session", value: value })
      ]);
    } catch (error) {
      return Promise.resolve();
    }
  }
  window.__ENGRAM_SET_NATIVE_BACKGROUND__ = setNativeBackground;
  window.__ENGRAM_SHOW_READY__ = function () {
    var dark = document.documentElement.classList.contains("dark");
    setNativeBackground(dark).then(function () {
      var revealed = false;
      function reveal() {
        if (revealed) return;
        revealed = true;
        window.__TAURI_INTERNALS__.invoke("plugin:window|show", { label: "session" }).catch(function () {});
      }
      window.requestAnimationFrame(function () { window.requestAnimationFrame(reveal); });
      window.setTimeout(reveal, 120);
    });
  };
  try {
    var stored = localStorage.getItem("engram-theme");
    var dark = stored === "dark" || (stored !== "light" && window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches);
    setNativeBackground(dark);
  } catch (error) {}
})();
"##;

#[cfg(target_os = "macos")]
mod fullscreen_animation {
    use block2::RcBlock;
    use objc2::{
        ffi,
        rc::Retained,
        runtime::{AnyObject, Imp, Sel},
        sel,
    };
    use objc2_app_kit::{NSWindow, NSWindowWillEnterFullScreenNotification};
    use objc2_foundation::{NSArray, NSNotification, NSNotificationCenter, NSRect};
    use std::{cell::Cell, ptr::NonNull};

    thread_local! {
        static WINDOWED_FRAME: Cell<Option<NSRect>> = const { Cell::new(None) };
    }

    unsafe extern "C-unwind" fn windows_to_exit(
        _: &AnyObject,
        _: Sel,
        window: &NSWindow,
    ) -> *mut NSArray<NSWindow> {
        if WINDOWED_FRAME.get().is_none() {
            return std::ptr::null_mut();
        }
        Retained::autorelease_return(NSArray::from_slice(&[window]))
    }

    unsafe extern "C-unwind" fn exit_animation(_: &AnyObject, _: Sel, window: &NSWindow, _: f64) {
        // The normal fullscreen animation crossfades two independently scaled window snapshots.
        // Set the real destination bounds once and let AppKit animate the Space transition itself.
        if let Some(frame) = WINDOWED_FRAME.take() {
            window.setFrame_display(frame, true);
        }
    }

    pub fn install(window: &tauri::WebviewWindow) -> tauri::Result<()> {
        unsafe {
            let native = &*window.ns_window()?.cast::<NSWindow>();
            let Some(delegate) = native.delegate() else {
                return Ok(());
            };
            let delegate_object: &AnyObject = delegate.as_ref();
            let class = delegate_object.class() as *const _ as *mut _;
            let custom_windows = sel!(customWindowsToExitFullScreenForWindow:);
            let custom_animation = sel!(window:startCustomAnimationToExitFullScreenWithDuration:);
            // Extend Tao's existing delegate with the optional AppKit hooks. Leave any future
            // upstream implementation in control and preserve all of Tao's existing callbacks.
            if !ffi::class_getInstanceMethod(class, custom_windows).is_null()
                || !ffi::class_getInstanceMethod(class, custom_animation).is_null()
            {
                return Ok(());
            }
            let animation_added = ffi::class_addMethod(
                class,
                custom_animation,
                std::mem::transmute::<
                    unsafe extern "C-unwind" fn(&AnyObject, Sel, &NSWindow, f64),
                    Imp,
                >(exit_animation),
                c"v@:@d".as_ptr(),
            );
            if !animation_added.as_bool() {
                return Ok(());
            }
            let windows_added = ffi::class_addMethod(
                class,
                custom_windows,
                std::mem::transmute::<
                    unsafe extern "C-unwind" fn(
                        &AnyObject,
                        Sel,
                        &NSWindow,
                    ) -> *mut NSArray<NSWindow>,
                    Imp,
                >(windows_to_exit),
                c"@@:@".as_ptr(),
            );
            if !windows_added.as_bool() {
                return Ok(());
            }
            // Save the exact frame before native fullscreen entry, including the screen origin.
            let callback = RcBlock::new(move |notification: NonNull<NSNotification>| {
                if let Some(object) = notification.as_ref().object() {
                    let window = &*Retained::as_ptr(&object).cast::<NSWindow>();
                    WINDOWED_FRAME.set(Some(window.frame()));
                }
            });
            let center = NSNotificationCenter::defaultCenter();
            let _ = center.addObserverForName_object_queue_usingBlock(
                Some(NSWindowWillEnterFullScreenNotification),
                Some(native),
                None,
                &callback,
            );
            // AppKit caches the optional delegate methods when a delegate is installed.
            native.setDelegate(None);
            native.setDelegate(Some(&delegate));
        }
        Ok(())
    }
}

#[cfg(target_os = "macos")]
fn configure_resize_rendering(window: &tauri::WebviewWindow) -> tauri::Result<()> {
    use objc2_app_kit::{
        NSView, NSViewLayerContentsPlacement, NSViewLayerContentsRedrawPolicy, NSWindow,
    };

    window.with_webview(|webview| unsafe {
        // AppKit's independent-axis scaling can stretch a cached webview frame during the
        // fullscreen-to-window animation. Keep its origin fixed and redraw at the resized bounds.
        let view = &*webview.inner().cast::<NSView>();
        view.setLayerContentsPlacement(NSViewLayerContentsPlacement::TopLeft);
        view.setLayerContentsRedrawPolicy(NSViewLayerContentsRedrawPolicy::DuringViewResize);
        let native = &*webview.ns_window().cast::<NSWindow>();
        if let Some(content) = native.contentView() {
            content.setLayerContentsPlacement(NSViewLayerContentsPlacement::TopLeft);
            content.setLayerContentsRedrawPolicy(NSViewLayerContentsRedrawPolicy::DuringViewResize);
        }
    })
}

#[cfg(target_os = "macos")]
fn observe_fullscreen(window: &tauri::WebviewWindow) -> tauri::Result<()> {
    use block2::RcBlock;
    use objc2::runtime::AnyObject;
    use objc2_app_kit::{
        NSWindowDidEnterFullScreenNotification, NSWindowDidExitFullScreenNotification,
        NSWindowWillExitFullScreenNotification,
    };
    use objc2_foundation::{NSNotification, NSNotificationCenter};
    use std::ptr::NonNull;

    // The session window lives for the lifetime of the app. The notification center retains
    // its observers, and filters notifications to this native window.
    let native = window.ns_window()?;
    let center = NSNotificationCenter::defaultCenter();
    unsafe {
        let native = &*native.cast::<AnyObject>();
        for (name, fullscreen) in [
            (NSWindowDidEnterFullScreenNotification, true),
            (NSWindowWillExitFullScreenNotification, false),
            (NSWindowDidExitFullScreenNotification, false),
        ] {
            let session = window.clone();
            let callback = RcBlock::new(move |_: NonNull<NSNotification>| {
                let _ = session.eval(format!(
                    "window.__ENGRAM_SET_MACOS_FULLSCREEN__?.({fullscreen})"
                ));
            });
            let _ = center.addObserverForName_object_queue_usingBlock(
                Some(name),
                Some(native),
                None,
                &callback,
            );
        }
    }
    Ok(())
}

#[cfg(target_os = "macos")]
pub fn run() {
    let app = tauri::Builder::default()
        .setup(|app| {
            let dir = app.path().app_data_dir()?.join("local");
            let port = core::start(&dir)?;
            let url: tauri::Url = format!("http://127.0.0.1:{port}/decks").parse()?;
            let allowed = url.origin();
            let startup_origin = allowed.clone();
            let initial_load = std::sync::atomic::AtomicBool::new(true);
            let window = WebviewWindowBuilder::new(app, "session", WebviewUrl::External(url))
                .title("Engram")
                .visible(false)
                .inner_size(1200.0, 850.0)
                .min_inner_size(420.0, 700.0)
                // The web app draws its own top bar; let it extend under the transparent title bar so
                // the traffic lights sit in the app header instead of a second native title bar.
                .title_bar_style(tauri::TitleBarStyle::Overlay)
                .hidden_title(true)
                // Default overlay buttons hug the window's top edge; drop them to the center of our 52px header.
                .traffic_light_position(LogicalPosition::new(16.0, 30.0))
                // The initial canvas is hidden while WebKit restores the user's theme.
                .background_color(Color(248, 250, 252, 255))
                .disable_drag_drop_handler()
                .initialization_script(DESKTOP_INIT_SCRIPT)
                .on_page_load(move |window, payload| {
                    use std::sync::atomic::Ordering;
                    use tauri::webview::PageLoadEvent;
                    if payload.event() == PageLoadEvent::Finished
                        && payload.url().origin() == startup_origin
                        && initial_load.swap(false, Ordering::Relaxed)
                    {
                        if window.eval("window.__ENGRAM_SHOW_READY__()").is_err() {
                            let _ = window.show();
                        }
                    }
                })
                .on_navigation(move |target| {
                    target.origin() == allowed || target.as_str() == "about:blank"
                })
                .on_new_window(|_, _| tauri::webview::NewWindowResponse::Deny)
                .build()?;
            // AppKit announces fullscreen exit before showing the traffic lights. Reserve their
            // space at that point, since a resize event arrives after the animation has begun.
            configure_resize_rendering(&window)?;
            fullscreen_animation::install(&window)?;
            observe_fullscreen(&window)?;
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

#[cfg(target_os = "ios")]
#[tauri::mobile_entry_point]
pub fn run() {
    tauri::Builder::default()
        .setup(|app| {
            let dir = app.path().app_data_dir()?.join("local");
            let port = core::start(&dir)?;
            let url: tauri::Url = format!("http://127.0.0.1:{port}/decks").parse()?;
            let allowed = url.origin();
            let window = WebviewWindowBuilder::new(app, "session", WebviewUrl::External(url))
                .background_color(Color(9, 9, 11, 255))
                .initialization_script(r#"
                    window.__ENGRAM_DESKTOP__ = true;
                    window.__ENGRAM_IOS__ = true;
                    window.__ENGRAM_SET_NATIVE_BACKGROUND__ = function(dark) {
                        document.title = dark ? 'Engram — dark' : 'Engram — light';
                    };
                "#)
                .initialization_script_for_all_frames(r#"
                    document.addEventListener('DOMContentLoaded', function() {
                        var style = document.createElement('style');
                        style.textContent = 'input, select, textarea { font-size: max(16px, 1em); }';
                        document.head.appendChild(style);
                    });
                "#)
                .on_document_title_changed(|window, title| {
                    if title != "Engram — dark" && title != "Engram — light" { return; }
                    let dark = title == "Engram — dark";
                    let _ = window.with_webview(move |webview| unsafe {
                        use objc2_ui_kit::{UIColor, UIUserInterfaceStyle, UIView};
                        let view = &*webview.inner().cast::<UIView>();
                        let (r, g, b) = if dark { (9.0, 9.0, 11.0) } else { (248.0, 250.0, 252.0) };
                        let color = UIColor::colorWithRed_green_blue_alpha(r / 255.0, g / 255.0, b / 255.0, 1.0);
                        if let Some(parent) = view.superview() { parent.setBackgroundColor(Some(&color)); }
                        if let Some(native) = view.window() {
                            native.setBackgroundColor(Some(&color));
                            native.setOverrideUserInterfaceStyle(if dark { UIUserInterfaceStyle::Dark } else { UIUserInterfaceStyle::Light });
                        }
                    });
                })
                .on_navigation(move |target| {
                    target.origin() == allowed || target.as_str() == "about:blank"
                })
                .on_new_window(|_, _| tauri::webview::NewWindowResponse::Deny)
                .build()?;
            window.with_webview(|webview| unsafe {
                use objc2_ui_kit::UIView;
                let view = &*webview.inner().cast::<UIView>();
                if let Some(parent) = view.superview() {
                    let safe = view.window().map(|window| window.safeAreaLayoutGuide())
                        .unwrap_or_else(|| parent.safeAreaLayoutGuide());
                    view.setTranslatesAutoresizingMaskIntoConstraints(false);
                    view.topAnchor().constraintEqualToAnchor(&safe.topAnchor()).setActive(true);
                    view.bottomAnchor().constraintEqualToAnchor(&safe.bottomAnchor()).setActive(true);
                    view.leadingAnchor().constraintEqualToAnchor(&safe.leadingAnchor()).setActive(true);
                    view.trailingAnchor().constraintEqualToAnchor(&safe.trailingAnchor()).setActive(true);
                }
            })?;
            Ok(())
        })
        .build(tauri::generate_context!())
        .expect("Unable to start Engram")
        .run(|_, event| {
            if matches!(event, tauri::RunEvent::Exit) {
                core::stop();
            }
        });
}

#[cfg(target_os = "windows")]
pub fn run() {
    let app = tauri::Builder::default()
        .setup(|app| {
            let dir = app.path().app_data_dir()?.join("local");
            let port = core::start(&dir)?;
            let url: tauri::Url = format!("http://127.0.0.1:{port}/decks").parse()?;
            let allowed = url.origin();
            let startup_origin = allowed.clone();
            let initial_load = std::sync::atomic::AtomicBool::new(true);
            let window = WebviewWindowBuilder::new(app, "session", WebviewUrl::External(url))
                .title("Engram")
                .visible(false)
                .inner_size(1200.0, 850.0)
                .min_inner_size(420.0, 700.0)
                .background_color(Color(248, 250, 252, 255))
                .disable_drag_drop_handler()
                .initialization_script(WINDOWS_INIT_SCRIPT)
                .on_page_load(move |window, payload| {
                    use std::sync::atomic::Ordering;
                    use tauri::webview::PageLoadEvent;
                    if payload.event() == PageLoadEvent::Finished
                        && payload.url().origin() == startup_origin
                        && initial_load.swap(false, Ordering::Relaxed)
                    {
                        if window.eval("window.__ENGRAM_SHOW_READY__()").is_err() {
                            let _ = window.show();
                        }
                    }
                })
                .on_navigation(move |target| {
                    target.origin() == allowed || target.as_str() == "about:blank"
                })
                .on_new_window(|_, _| tauri::webview::NewWindowResponse::Deny)
                .build()?;
            let _ = window;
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

#[cfg(not(any(target_os = "macos", target_os = "ios", target_os = "windows")))]
pub fn run() {
    panic!("Native core bindings for this target are not implemented yet");
}
