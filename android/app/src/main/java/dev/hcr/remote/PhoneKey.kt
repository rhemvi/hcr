package dev.hcr.remote

import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import com.jcraft.jsch.Identity
import java.io.ByteArrayOutputStream
import java.io.DataOutputStream
import java.security.KeyPairGenerator
import java.security.KeyStore
import java.security.PrivateKey
import java.security.Signature
import java.security.interfaces.RSAPublicKey
import java.util.Base64

class PhoneKey(private val signer: PrivateKey, publicKey: RSAPublicKey) : Identity {
    private val blob = fields("ssh-rsa".toByteArray(), publicKey.publicExponent.toByteArray(), publicKey.modulus.toByteArray())
    val authorizedKey = "ssh-rsa ${Base64.getEncoder().encodeToString(blob)} hcr-android"

    override fun getName() = "hcr-android"
    override fun getAlgName() = "ssh-rsa"
    override fun getPublicKeyBlob() = blob.copyOf()
    override fun isEncrypted() = false
    override fun setPassphrase(passphrase: ByteArray?) = true
    override fun clear() = Unit

    override fun getSignature(data: ByteArray) = getSignature(data, "rsa-sha2-256")

    override fun getSignature(data: ByteArray, algorithm: String): ByteArray? {
        val digest = when (algorithm) {
            "rsa-sha2-512" -> "SHA512withRSA"
            "rsa-sha2-256" -> "SHA256withRSA"
            else -> return null
        }
        val signature = Signature.getInstance(digest)
        signature.initSign(signer)
        signature.update(data)
        return fields(algorithm.toByteArray(), signature.sign())
    }

    private fun fields(vararg values: ByteArray): ByteArray {
        val bytes = ByteArrayOutputStream()
        DataOutputStream(bytes).use { out ->
            for (value in values) {
                out.writeInt(value.size)
                out.write(value)
            }
        }
        return bytes.toByteArray()
    }

    companion object {
        private const val alias = "hcr-remote-v1"

        @Synchronized
        fun load(): PhoneKey {
            val store = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }
            if (!store.containsAlias(alias)) {
                val generator = KeyPairGenerator.getInstance(KeyProperties.KEY_ALGORITHM_RSA, "AndroidKeyStore")
                generator.initialize(
                    KeyGenParameterSpec.Builder(alias, KeyProperties.PURPOSE_SIGN)
                        .setKeySize(3072)
                        .setDigests(KeyProperties.DIGEST_SHA256, KeyProperties.DIGEST_SHA512)
                        .setSignaturePaddings(KeyProperties.SIGNATURE_PADDING_RSA_PKCS1)
                        .build()
                )
                generator.generateKeyPair()
            }
            return PhoneKey(store.getKey(alias, null) as PrivateKey, store.getCertificate(alias).publicKey as RSAPublicKey)
        }
    }
}
