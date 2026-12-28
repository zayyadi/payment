package ng.payments.payments_app

import android.content.Context
import android.content.pm.PackageManager
import android.os.Build
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyPermanentlyInvalidatedException
import android.security.keystore.KeyProperties
import android.security.keystore.StrongBoxUnavailableException
import android.util.Base64
import java.security.KeyPairGenerator
import java.security.KeyStore
import java.security.MessageDigest
import java.security.Signature
import java.security.UnrecoverableKeyException
import java.security.spec.ECGenParameterSpec
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/**
 * In-house security module (ADR 0015 §1). Keys never leave the Android Keystore:
 *
 * - device key: ECDSA P-256, no user presence, signs login/refresh/enroll
 *   messages and every state-changing request;
 * - approval key: ECDSA P-256 that signs only after a strong biometric check,
 *   through [ApprovalPrompt] (ADR 0016). A new fingerprint invalidates it;
 * - store key: AES-256-GCM, encrypts tokens kept in SharedPreferences.
 *
 * StrongBox is used when the phone has it, otherwise the TEE.
 */
class SecurityModule(private val context: Context) {
    private val keyStore = KeyStore.getInstance(ANDROID_KEYSTORE).apply { load(null) }
    private val prefs = context.getSharedPreferences("secure_store", Context.MODE_PRIVATE)

    private fun hasStrongBox(): Boolean =
        Build.VERSION.SDK_INT >= Build.VERSION_CODES.P &&
            context.packageManager.hasSystemFeature(PackageManager.FEATURE_STRONGBOX_KEYSTORE)

    /** Returns the device key's public key (base64 SPKI DER), creating it once. */
    fun ensureDeviceKey(): String {
        if (!keyStore.containsAlias(DEVICE_KEY)) {
            generateEcKey(DEVICE_KEY, biometric = false)
        }
        return publicKey(DEVICE_KEY)
    }

    /**
     * Returns the approval key's public key, creating it once, or null when the
     * phone has no strong biometric enrolled (the key cannot exist then) or is
     * older than Android 9 (no system biometric prompt). Such phones use the PIN.
     */
    fun ensureApprovalKey(): String? {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.P) return null
        if (!keyStore.containsAlias(approvalAlias())) {
            try {
                generateEcKey(approvalAlias(), biometric = true)
            } catch (e: Exception) {
                return null
            }
        }
        return publicKey(approvalAlias())
    }

    /**
     * Creates a replacement approval key beside the current one and returns its
     * public key, or null when no strong biometric is enrolled. It is used only
     * after [promoteApprovalKey], once the server has accepted it.
     */
    fun newApprovalKey(): String? {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.P) return null
        return try {
            generateEcKey(spareAlias(), biometric = true)
            publicKey(spareAlias())
        } catch (e: Exception) {
            null
        }
    }

    /** Makes the key from [newApprovalKey] the current approval key. */
    fun promoteApprovalKey() {
        check(keyStore.containsAlias(spareAlias())) { "no replacement key" }
        val old = approvalAlias()
        prefs.edit().putString(APPROVAL_ALIAS, spareAlias()).commit()
        if (keyStore.containsAlias(old)) keyStore.deleteEntry(old)
    }

    /**
     * A signature object over the approval key, ready for the biometric prompt to
     * unlock. Throws [ApprovalKeyInvalidated] when the key is gone or a new
     * fingerprint invalidated it; a cancelled prompt is not that.
     */
    fun approvalSignature(): Signature {
        try {
            val key = keyStore.getKey(approvalAlias(), null) as? java.security.PrivateKey ?: throw ApprovalKeyInvalidated()
            return Signature.getInstance("SHA256withECDSA").apply { initSign(key) }
        } catch (e: KeyPermanentlyInvalidatedException) {
            throw ApprovalKeyInvalidated()
        } catch (e: UnrecoverableKeyException) {
            throw ApprovalKeyInvalidated()
        }
    }

    class ApprovalKeyInvalidated : Exception()

    // Keystore entries cannot be renamed, so a replacement key takes the other of
    // two aliases and a preference records which one is current.
    private fun approvalAlias(): String = prefs.getString(APPROVAL_ALIAS, APPROVAL_KEY_A)!!
    private fun spareAlias(): String = if (approvalAlias() == APPROVAL_KEY_A) APPROVAL_KEY_B else APPROVAL_KEY_A

    private fun generateEcKey(alias: String, biometric: Boolean) {
        fun spec(strongBox: Boolean): KeyGenParameterSpec {
            val b = KeyGenParameterSpec.Builder(alias, KeyProperties.PURPOSE_SIGN)
                .setAlgorithmParameterSpec(ECGenParameterSpec("secp256r1"))
                .setDigests(KeyProperties.DIGEST_SHA256)
            if (biometric) {
                b.setUserAuthenticationRequired(true)
                b.setInvalidatedByBiometricEnrollment(true)
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                    b.setUserAuthenticationParameters(0, KeyProperties.AUTH_BIOMETRIC_STRONG)
                }
            }
            if (strongBox && Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) b.setIsStrongBoxBacked(true)
            return b.build()
        }
        val gen = KeyPairGenerator.getInstance(KeyProperties.KEY_ALGORITHM_EC, ANDROID_KEYSTORE)
        try {
            gen.initialize(spec(hasStrongBox()))
            gen.generateKeyPair()
        } catch (e: StrongBoxUnavailableException) {
            gen.initialize(spec(false))
            gen.generateKeyPair()
        }
    }

    private fun publicKey(alias: String): String =
        Base64.encodeToString(keyStore.getCertificate(alias).publicKey.encoded, Base64.NO_WRAP)

    /** Signs message with the device key: base64 ASN.1 DER ECDSA over SHA-256. */
    fun signWithDeviceKey(message: ByteArray): String {
        val key = keyStore.getKey(DEVICE_KEY, null) as java.security.PrivateKey
        val sig = Signature.getInstance("SHA256withECDSA")
        sig.initSign(key)
        sig.update(message)
        return Base64.encodeToString(sig.sign(), Base64.NO_WRAP)
    }

    /** True when the device key is held in StrongBox or the TEE. */
    fun isHardwareBacked(): Boolean {
        if (!keyStore.containsAlias(DEVICE_KEY)) return false
        val key = keyStore.getKey(DEVICE_KEY, null) as java.security.PrivateKey
        val factory = java.security.KeyFactory.getInstance(key.algorithm, ANDROID_KEYSTORE)
        val info = factory.getKeySpec(key, android.security.keystore.KeyInfo::class.java)
        return if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            info.securityLevel != KeyProperties.SECURITY_LEVEL_SOFTWARE
        } else {
            @Suppress("DEPRECATION") info.isInsideSecureHardware
        }
    }

    fun sha256Hex(data: ByteArray): String =
        MessageDigest.getInstance("SHA-256").digest(data).joinToString("") { "%02x".format(it) }

    // --- encrypted storage --------------------------------------------------

    private fun storeKey(): SecretKey {
        (keyStore.getKey(STORE_KEY, null) as? SecretKey)?.let { return it }
        val gen = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, ANDROID_KEYSTORE)
        gen.init(
            KeyGenParameterSpec.Builder(STORE_KEY, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .setKeySize(256)
                .build()
        )
        return gen.generateKey()
    }

    fun writeSecret(name: String, value: String) {
        val cipher = Cipher.getInstance(AES_GCM)
        cipher.init(Cipher.ENCRYPT_MODE, storeKey())
        val ct = cipher.doFinal(value.toByteArray(Charsets.UTF_8))
        val packed = cipher.iv + ct
        prefs.edit().putString(name, Base64.encodeToString(packed, Base64.NO_WRAP)).apply()
    }

    fun readSecret(name: String): String? {
        val packed = prefs.getString(name, null)?.let { Base64.decode(it, Base64.NO_WRAP) } ?: return null
        return try {
            val cipher = Cipher.getInstance(AES_GCM)
            cipher.init(Cipher.DECRYPT_MODE, storeKey(), GCMParameterSpec(128, packed, 0, 12))
            String(cipher.doFinal(packed, 12, packed.size - 12), Charsets.UTF_8)
        } catch (e: Exception) {
            prefs.edit().remove(name).apply() // unreadable (key reset): forget it
            null
        }
    }

    fun deleteSecret(name: String) = prefs.edit().remove(name).apply()

    /** Forgets the device: keys and stored tokens (used when the server revoked it). */
    fun resetDevice() {
        listOf(DEVICE_KEY, APPROVAL_KEY_A, APPROVAL_KEY_B).forEach { if (keyStore.containsAlias(it)) keyStore.deleteEntry(it) }
        prefs.edit().clear().apply()
    }

    companion object {
        private const val ANDROID_KEYSTORE = "AndroidKeyStore"
        private const val DEVICE_KEY = "payments.device_key.v1"
        private const val APPROVAL_KEY_A = "payments.approval_key.v1"
        private const val APPROVAL_KEY_B = "payments.approval_key.v1b"
        private const val APPROVAL_ALIAS = "approval_key_alias"
        private const val STORE_KEY = "payments.store_key.v1"
        private const val AES_GCM = "AES/GCM/NoPadding"
    }
}
