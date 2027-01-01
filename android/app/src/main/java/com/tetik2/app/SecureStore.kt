package com.tetik2.app

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import java.security.KeyStore
import java.util.UUID
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/**
 * Stores session token and client configuration.
 * The ephemeral session Bearer token is encrypted with an Android Keystore AES-256-GCM key
 * and is never exposed to WebView storage or backup. Binance API keys are never accepted or stored.
 */
class SecureStore(context: Context) {
    private val prefs = context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)

    var serverUrl: String
        get() = prefs.getString(KEY_SERVER_URL, "") ?: ""
        set(value) = prefs.edit().putString(KEY_SERVER_URL, value).apply()

    var allowCleartextLocal: Boolean
        get() = prefs.getBoolean(KEY_ALLOW_CLEARTEXT, false)
        set(value) = prefs.edit().putBoolean(KEY_ALLOW_CLEARTEXT, value).apply()

    var notificationsEnabled: Boolean
        get() = prefs.getBoolean(KEY_NOTIF_ENABLED, true)
        set(value) = prefs.edit().putBoolean(KEY_NOTIF_ENABLED, value).apply()

    var realtimeServiceEnabled: Boolean
        get() = prefs.getBoolean(KEY_REALTIME_SERVICE, false)
        set(value) = prefs.edit().putBoolean(KEY_REALTIME_SERVICE, value).apply()

    var notificationCursor: String
        get() = prefs.getString(KEY_NOTIF_CURSOR, "") ?: ""
        set(value) = prefs.edit().putString(KEY_NOTIF_CURSOR, value).apply()

    var lastNotificationError: String
        get() = prefs.getString(KEY_NOTIF_ERROR, "") ?: ""
        set(value) = prefs.edit().putString(KEY_NOTIF_ERROR, value).apply()

    val deviceId: String
        get() {
            val existing = prefs.getString(KEY_DEVICE_ID, null)
            if (!existing.isNullOrBlank()) return existing
            val created = "android-" + UUID.randomUUID().toString().replace("-", "").take(16)
            prefs.edit().putString(KEY_DEVICE_ID, created).apply()
            return created
        }

    fun getSessionToken(): String {
        val blob = prefs.getString(KEY_ENC_TOKEN, null) ?: return ""
        return try {
            decrypt(blob)
        } catch (_: Exception) {
            clearSession()
            ""
        }
    }

    fun setSessionToken(token: String) {
        if (token.isBlank()) {
            clearSession()
            return
        }
        val encrypted = encrypt(token)
        prefs.edit().putString(KEY_ENC_TOKEN, encrypted).apply()
    }

    fun hasSession(): Boolean = getSessionToken().isNotEmpty()

    fun clearSession() {
        prefs.edit()
            .remove(KEY_ENC_TOKEN)
            .remove(KEY_NOTIF_CURSOR)
            .remove(KEY_NOTIF_ERROR)
            .apply()
    }

    private fun getOrCreateKey(): SecretKey {
        val ks = KeyStore.getInstance(ANDROID_KEYSTORE).apply { load(null) }
        val existing = ks.getKey(KEY_ALIAS, null) as? SecretKey
        if (existing != null) return existing
        val gen = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, ANDROID_KEYSTORE)
        val spec = KeyGenParameterSpec.Builder(
            KEY_ALIAS,
            KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT,
        )
            .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
            .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
            .setKeySize(256)
            .build()
        gen.init(spec)
        return gen.generateKey()
    }

    private fun encrypt(plainText: String): String {
        val cipher = Cipher.getInstance(TRANSFORMATION)
        cipher.init(Cipher.ENCRYPT_MODE, getOrCreateKey())
        val iv = cipher.iv
        val cipherText = cipher.doFinal(plainText.toByteArray(Charsets.UTF_8))
        val packed = ByteArray(iv.size + cipherText.size)
        System.arraycopy(iv, 0, packed, 0, iv.size)
        System.arraycopy(cipherText, 0, packed, iv.size, cipherText.size)
        return Base64.encodeToString(packed, Base64.NO_WRAP)
    }

    private fun decrypt(encoded: String): String {
        val packed = Base64.decode(encoded, Base64.NO_WRAP)
        if (packed.size <= GCM_IV_LENGTH) error("corrupt token payload")
        val iv = packed.copyOfRange(0, GCM_IV_LENGTH)
        val cipherText = packed.copyOfRange(GCM_IV_LENGTH, packed.size)
        val cipher = Cipher.getInstance(TRANSFORMATION)
        cipher.init(Cipher.DECRYPT_MODE, getOrCreateKey(), GCMParameterSpec(GCM_TAG_BITS, iv))
        return String(cipher.doFinal(cipherText), Charsets.UTF_8)
    }

    companion object {
        private const val PREFS_NAME = "tetik2_secure_prefs"
        private const val ANDROID_KEYSTORE = "AndroidKeyStore"
        private const val KEY_ALIAS = "tetik2_session_key_v1"
        private const val TRANSFORMATION = "AES/GCM/NoPadding"
        private const val GCM_IV_LENGTH = 12
        private const val GCM_TAG_BITS = 128

        private const val KEY_SERVER_URL = "server_url"
        private const val KEY_ALLOW_CLEARTEXT = "allow_cleartext_local"
        private const val KEY_ENC_TOKEN = "session_token_gcm"
        private const val KEY_NOTIF_ENABLED = "notif_enabled"
        private const val KEY_REALTIME_SERVICE = "notif_realtime_service"
        private const val KEY_NOTIF_CURSOR = "notif_cursor"
        private const val KEY_NOTIF_ERROR = "notif_last_error"
        private const val KEY_DEVICE_ID = "device_id"
    }
}
