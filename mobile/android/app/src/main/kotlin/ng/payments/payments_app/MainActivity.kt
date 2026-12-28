package ng.payments.payments_app

import android.os.Build
import android.os.Bundle
import android.view.WindowManager
import io.flutter.embedding.android.FlutterActivity
import io.flutter.embedding.engine.FlutterEngine
import io.flutter.plugin.common.MethodChannel
import java.util.concurrent.Executors

class MainActivity : FlutterActivity() {
    private val worker = Executors.newSingleThreadExecutor()

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        // No screenshots, screen recording or recents thumbnail of money screens.
        window.setFlags(WindowManager.LayoutParams.FLAG_SECURE, WindowManager.LayoutParams.FLAG_SECURE)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) setRecentsScreenshotEnabled(false)
    }

    override fun configureFlutterEngine(flutterEngine: FlutterEngine) {
        super.configureFlutterEngine(flutterEngine)
        val security = SecurityModule(applicationContext)
        val approvals = ApprovalPrompt(this, security)
        MethodChannel(flutterEngine.dartExecutor.binaryMessenger, "ng.payments/security")
            .setMethodCallHandler { call, result ->
                if (call.method == "signWithApprovalKey") { // shows UI: stays on the UI thread
                    approvals.sign(call.argument("message")!!, call.argument("title")!!, call.argument("subtitle")!!, result)
                    return@setMethodCallHandler
                }
                // Keystore operations can be slow (StrongBox): keep them off the UI thread.
                worker.execute {
                    try {
                        val value: Any? = when (call.method) {
                            "ensureDeviceKey" -> security.ensureDeviceKey()
                            "ensureApprovalKey" -> security.ensureApprovalKey()
                            "newApprovalKey" -> security.newApprovalKey()
                            "promoteApprovalKey" -> security.promoteApprovalKey()
                            "isHardwareBacked" -> security.isHardwareBacked()
                            "signWithDeviceKey" -> security.signWithDeviceKey(call.argument<ByteArray>("message")!!)
                            "sha256Hex" -> security.sha256Hex(call.argument<ByteArray>("data")!!)
                            "writeSecret" -> security.writeSecret(call.argument("name")!!, call.argument("value")!!)
                            "readSecret" -> security.readSecret(call.argument("name")!!)
                            "deleteSecret" -> security.deleteSecret(call.argument("name")!!)
                            "resetDevice" -> security.resetDevice()
                            "deviceModel" -> "${Build.MANUFACTURER} ${Build.MODEL}".take(64)
                            else -> {
                                runOnUiThread { result.notImplemented() }
                                return@execute
                            }
                        }
                        runOnUiThread { result.success(if (value is Unit) null else value) }
                    } catch (e: Exception) {
                        runOnUiThread { result.error("security_error", e.javaClass.simpleName, null) }
                    }
                }
            }
    }
}
