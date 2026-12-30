package com.tetik2.app

import android.Manifest
import android.annotation.SuppressLint
import android.content.Intent
import android.graphics.Color
import android.os.Build
import android.os.Bundle
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebSettings
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.activity.OnBackPressedCallback
import androidx.activity.result.contract.ActivityResultContracts
import androidx.appcompat.app.AppCompatActivity
import androidx.core.view.WindowCompat
import androidx.webkit.WebViewAssetLoader
import org.json.JSONObject

class MainActivity : AppCompatActivity() {
    private lateinit var webView: WebView
    private lateinit var store: SecureStore
    private lateinit var bridge: NativeBridge
    private var pendingRoute: String? = null

    private val permissionLauncher = registerForActivityResult(
        ActivityResultContracts.RequestPermission(),
    ) { granted ->
        if (granted && store.hasSession() && store.notificationsEnabled) {
            PollingPushProvider().syncRegistration(this, store, ApiClient(store))
        }
        bridge.notifyStateChanged()
    }

    @SuppressLint("SetJavaScriptEnabled")
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        store = SecureStore(this)
        pendingRoute = intent?.getStringExtra(NotificationHelper.EXTRA_ROUTE)

        val assetLoader = WebViewAssetLoader.Builder()
            .setDomain(APP_DOMAIN)
            .addPathHandler("/", WebViewAssetLoader.AssetsPathHandler(this))
            .build()

        webView = WebView(this).apply {
            setBackgroundColor(COLOR_DARK_BG)
            settings.apply {
                javaScriptEnabled = true
                domStorageEnabled = true
                allowFileAccess = false
                allowContentAccess = false
                cacheMode = WebSettings.LOAD_DEFAULT
                mixedContentMode = WebSettings.MIXED_CONTENT_NEVER_ALLOW
            }
            webViewClient = object : WebViewClient() {
                override fun shouldInterceptRequest(
                    view: WebView,
                    request: WebResourceRequest,
                ): WebResourceResponse? {
                    val uri = request.url
                    if (uri.scheme != "https" || uri.host != APP_DOMAIN) {
                        return WebResourceResponse("text/plain", "utf-8", 403, "Blocked", emptyMap(), null)
                    }
                    val reqPath = uri.path ?: "/"
                    // Map SPA routes to bundled index.html; serve real static files from assets/www.
                    val assetPath = if (reqPath == "/" || !reqPath.contains('.')) {
                        "/www/index.html"
                    } else {
                        "/www$reqPath"
                    }
                    val mappedUri = uri.buildUpon().path(assetPath).build()
                    val response = assetLoader.shouldInterceptRequest(mappedUri) ?: return null
                    val headers = HashMap(response.responseHeaders ?: emptyMap())
                    headers["Content-Security-Policy"] = STRICT_CSP
                    headers["X-Content-Type-Options"] = "nosniff"
                    response.responseHeaders = headers
                    return response
                }

                override fun shouldOverrideUrlLoading(
                    view: WebView,
                    request: WebResourceRequest,
                ): Boolean {
                    val uri = request.url
                    // Keep navigation strictly inside the bundled app origin.
                    return uri.scheme != "https" || uri.host != APP_DOMAIN
                }

                override fun onPageFinished(view: WebView, url: String) {
                    super.onPageFinished(view, url)
                    dispatchPendingRoute()
                }
            }
        }

        bridge = NativeBridge(
            context = this,
            webView = webView,
            store = store,
            onThemeChange = { theme -> applySystemChrome(theme) },
            onRequestPermission = { requestNotifPermission() },
        )
        webView.addJavascriptInterface(bridge, "TetikAndroid")
        setContentView(webView)
        applySystemChrome("dark")

        onBackPressedDispatcher.addCallback(
            this,
            object : OnBackPressedCallback(true) {
                override fun handleOnBackPressed() {
                    if (webView.canGoBack()) webView.goBack() else finish()
                }
            },
        )

        if (store.hasSession() && store.notificationsEnabled) {
            PollingPushProvider().syncRegistration(this, store, ApiClient(store))
        }

        webView.loadUrl("https://$APP_DOMAIN/")
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        val route = intent.getStringExtra(NotificationHelper.EXTRA_ROUTE)
        if (!route.isNullOrBlank()) {
            pendingRoute = route
            dispatchPendingRoute()
        }
    }

    override fun onResume() {
        super.onResume()
        if (::bridge.isInitialized) {
            bridge.notifyStateChanged()
        }
    }

    override fun onDestroy() {
        if (::bridge.isInitialized) {
            bridge.shutdown()
        }
        webView.destroy()
        super.onDestroy()
    }

    private fun dispatchPendingRoute() {
        val route = pendingRoute ?: return
        pendingRoute = null
        val safe = NotificationHelper.sanitizeRoute(route)
        val quoted = JSONObject.quote(safe)
        webView.evaluateJavascript(
            "window.__tetikNativeNavigate && window.__tetikNativeNavigate($quoted);",
            null,
        )
    }

    private fun requestNotifPermission() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            permissionLauncher.launch(Manifest.permission.POST_NOTIFICATIONS)
        } else {
            bridge.notifyStateChanged()
        }
    }

    private fun applySystemChrome(theme: String) {
        val light = theme == "light"
        val bg = if (light) COLOR_LIGHT_BG else COLOR_DARK_BG
        window.statusBarColor = bg
        window.navigationBarColor = bg
        webView.setBackgroundColor(bg)
        WindowCompat.getInsetsController(window, webView).apply {
            isAppearanceLightStatusBars = light
            isAppearanceLightNavigationBars = light
        }
    }

    companion object {
        private const val APP_DOMAIN = "tetik.local"
        private const val STRICT_CSP =
            "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self'; font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'self'; frame-ancestors 'none'; form-action 'self'"
        private val COLOR_DARK_BG = Color.parseColor("#1c1d1b")
        private val COLOR_LIGHT_BG = Color.parseColor("#e6e8e3")
    }
}
