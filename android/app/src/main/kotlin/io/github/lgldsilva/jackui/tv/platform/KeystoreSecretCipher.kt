package io.github.lgldsilva.jackui.tv.platform

import android.os.Build
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyPermanentlyInvalidatedException
import android.security.keystore.KeyProperties
import io.github.lgldsilva.jackui.tv.core.session.SecretCipher
import io.github.lgldsilva.jackui.tv.core.session.TransientStorageException
import java.security.GeneralSecurityException
import java.security.KeyStore
import java.security.ProviderException
import java.security.UnrecoverableKeyException
import javax.crypto.AEADBadTagException
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/**
 * AES-256-GCM with a non-exportable key in the Android Keystore. Layout:
 * `[ivLength][iv][ciphertext+tag]`. A wiped keystore makes [decrypt] throw,
 * which the credential store treats as "pair again".
 */
class KeystoreSecretCipher(
    private val alias: String = "jackui_tv_device_key",
) : SecretCipher {
    override fun encrypt(plain: ByteArray): ByteArray {
        val cipher = Cipher.getInstance(TRANSFORMATION)
        cipher.init(Cipher.ENCRYPT_MODE, key())
        val iv = cipher.iv
        return byteArrayOf(iv.size.toByte()) + iv + cipher.doFinal(plain)
    }

    override fun decrypt(sealed: ByteArray): ByteArray {
        require(sealed.isNotEmpty()) { "empty ciphertext" }
        val ivLen = sealed[0].toInt()
        require(ivLen in MIN_IV..MAX_IV && sealed.size > 1 + ivLen) { "bad ciphertext header" }
        return try {
            val cipher = Cipher.getInstance(TRANSFORMATION)
            cipher.init(Cipher.DECRYPT_MODE, key(), GCMParameterSpec(TAG_BITS, sealed, 1, ivLen))
            cipher.doFinal(sealed, 1 + ivLen, sealed.size - 1 - ivLen)
        } catch (e: GeneralSecurityException) {
            throw classify(e)
        } catch (e: ProviderException) {
            throw TransientStorageException(e)
        }
    }

    /**
     * Only proof that the key or data is gone for good drops the device key;
     * AndroidKeyStore wraps transient errors (keystore2 not ready after boot,
     * SYSTEM_ERROR) in a plain InvalidKeyException, which must be kept.
     */
    private fun classify(e: GeneralSecurityException): Exception {
        val permanent =
            e is AEADBadTagException ||
                e is KeyPermanentlyInvalidatedException ||
                e is UnrecoverableKeyException
        if (permanent) return e
        return if (isPermanentKeystoreFailure(e)) e else TransientStorageException(e)
    }

    /** API 33+ tells transient from permanent keystore2 errors; below that, assume transient (keep the key). */
    private fun isPermanentKeystoreFailure(e: GeneralSecurityException): Boolean {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU) return false
        val ks = e.cause as? android.security.KeyStoreException ?: return false
        return !ks.isTransientFailure
    }

    @Synchronized
    private fun key(): SecretKey {
        val ks = KeyStore.getInstance(KEYSTORE).apply { load(null) }
        (ks.getEntry(alias, null) as? KeyStore.SecretKeyEntry)?.let { return it.secretKey }
        val spec =
            KeyGenParameterSpec
                .Builder(alias, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .setKeySize(KEY_BITS)
                .build()
        return KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, KEYSTORE).run {
            init(spec)
            generateKey()
        }
    }

    private companion object {
        const val KEYSTORE = "AndroidKeyStore"
        const val TRANSFORMATION = "AES/GCM/NoPadding"
        const val KEY_BITS = 256
        const val TAG_BITS = 128
        const val MIN_IV = 12
        const val MAX_IV = 16
    }
}
