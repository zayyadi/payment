package ng.payments.payments_app

import android.app.Activity
import android.hardware.biometrics.BiometricManager
import android.hardware.biometrics.BiometricPrompt
import android.os.Build
import android.os.CancellationSignal
import android.util.Base64
import io.flutter.plugin.common.MethodChannel

/**
 * Shows the system biometric prompt and signs an approval message with the key it
 * unlocks (ADR 0016 §1). The prompt repeats what is being approved, so the user
 * sees the amount and payee in system UI. Uses the platform prompt (Android 9+),
 * so no extra library is needed.
 *
 * Error codes: approval_key_invalidated, approval_cancelled, biometric_lockout,
 * biometric_unavailable.
 */
class ApprovalPrompt(private val activity: Activity, private val security: SecurityModule) {
    fun sign(message: ByteArray, title: String, subtitle: String, result: MethodChannel.Result) {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.P) {
            result.error("biometric_unavailable", null, null)
            return
        }
        val signature = try {
            security.approvalSignature()
        } catch (e: SecurityModule.ApprovalKeyInvalidated) {
            result.error("approval_key_invalidated", null, null)
            return
        } catch (e: Exception) {
            result.error("security_error", e.javaClass.simpleName, null)
            return
        }
        // The platform can report both the button and a cancel error: answer once.
        var answered = false
        fun answer(block: () -> Unit) {
            if (!answered) {
                answered = true
                block()
            }
        }
        val executor = activity.mainExecutor
        val prompt = BiometricPrompt.Builder(activity)
            .setTitle(title)
            .setSubtitle(subtitle)
            .setNegativeButton("Cancel", executor) { _, _ -> answer { result.error("approval_cancelled", null, null) } }
            .apply {
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                    setAllowedAuthenticators(BiometricManager.Authenticators.BIOMETRIC_STRONG)
                }
            }
            .build()
        prompt.authenticate(
            BiometricPrompt.CryptoObject(signature), CancellationSignal(), executor,
            object : BiometricPrompt.AuthenticationCallback() {
                override fun onAuthenticationSucceeded(auth: BiometricPrompt.AuthenticationResult) = answer {
                    try {
                        val signer = checkNotNull(auth.cryptoObject?.signature)
                        signer.update(message)
                        result.success(Base64.encodeToString(signer.sign(), Base64.NO_WRAP))
                    } catch (e: Exception) {
                        result.error("security_error", e.javaClass.simpleName, null)
                    }
                }

                override fun onAuthenticationError(code: Int, text: CharSequence?) = answer {
                    val name = when (code) {
                        BiometricPrompt.BIOMETRIC_ERROR_USER_CANCELED, BiometricPrompt.BIOMETRIC_ERROR_CANCELED,
                        BiometricPrompt.BIOMETRIC_ERROR_TIMEOUT -> "approval_cancelled"
                        BiometricPrompt.BIOMETRIC_ERROR_LOCKOUT, BiometricPrompt.BIOMETRIC_ERROR_LOCKOUT_PERMANENT -> "biometric_lockout"
                        else -> "biometric_unavailable"
                    }
                    result.error(name, null, null)
                }
            },
        )
    }
}
