package dev.hcr.remote

import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Test
import java.io.DataInputStream
import java.security.KeyPairGenerator
import java.security.Signature
import java.security.interfaces.RSAPublicKey
import java.util.Base64

class RemoteTest {
    @Test fun directoryIsData() {
        val path = "projects/front end\"\nsecond"
        val line = Protocol.subscribe(42, path)
        assertFalse(line.contains('\n'))
        val request = JSONObject(line)
        assertEquals(42, request.getInt("id"))
        assertEquals("task.subscribe", request.getString("method"))
        assertEquals(path, request.getJSONObject("params").getString("directory"))
    }

    @Test fun snapshotsAndChanges() {
        val result = """{"directory":"","tasks":[{"project":"/home/dev/app","name":"serve","address":"t3","status":"Running","active":true}]}"""
        val first = Protocol.parse("""{"jsonrpc":"2.0","id":1,"result":$result}""")
        assertEquals("serve", first.tasks.single().name)
        assertTrue(first.tasks.single().active)
        val change = Protocol.parse("""{"jsonrpc":"2.0","method":"task.updated","params":{"directory":"","tasks":[]}}""")
        assertTrue(change.tasks.isEmpty())
        assertThrows(RequestError::class.java) {
            Protocol.parse("""{"jsonrpc":"2.0","id":2,"error":{"code":-32602,"message":"Bad directory"}}""")
        }
    }

    @Test fun sshIdentityAndHostVerification() {
        val pair = KeyPairGenerator.getInstance("RSA").apply { initialize(2048) }.generateKeyPair()
        val key = PhoneKey(pair.private, pair.public as RSAPublicKey)
        val blob = Base64.getDecoder().decode(key.authorizedKey.split(" ")[1])
        assertArrayEquals(blob, key.publicKeyBlob)
        val host = PinnedHost(null)
        assertNotEquals(0, host.check("dev", blob))
        val trusted = PinnedHost(host.unknown!!.fingerprint)
        assertEquals(0, trusted.check("dev", blob))
        assertNotEquals(0, trusted.check("dev", blob + 1.toByte()))
        assertTrue(trusted.changed)
        val data = "signature test".toByteArray()
        for (size in listOf(256, 512)) {
            val algorithm = "rsa-sha2-$size"
            val signed = key.getSignature(data, algorithm)!!
            val input = DataInputStream(signed.inputStream())
            assertEquals(algorithm, String(input.readNBytes(input.readInt())))
            val verifier = Signature.getInstance("SHA${size}withRSA")
            verifier.initVerify(pair.public)
            verifier.update(data)
            assertTrue(verifier.verify(input.readNBytes(input.readInt())))
        }
        assertNull(key.getSignature(data, "ssh-rsa"))
    }
}
