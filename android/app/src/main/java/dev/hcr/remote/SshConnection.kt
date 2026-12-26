package dev.hcr.remote

import com.jcraft.jsch.ChannelExec
import com.jcraft.jsch.HostKey
import com.jcraft.jsch.HostKeyRepository
import com.jcraft.jsch.JSch
import com.jcraft.jsch.JSchException
import com.jcraft.jsch.Session
import com.jcraft.jsch.UserInfo
import java.io.ByteArrayOutputStream
import java.io.Closeable
import java.io.IOException
import java.io.OutputStream
import java.security.MessageDigest
import java.util.Base64
import java.util.concurrent.Executors

data class Endpoint(val host: String, val port: Int, val user: String) {
    val server = "[$host]:$port"
}

class UnknownHostKey(val fingerprint: String, val algorithm: String) : Exception()

class PinnedHost(private val expected: String?) : HostKeyRepository {
    var unknown: UnknownHostKey? = null
    var changed = false

    override fun check(host: String, key: ByteArray): Int {
        val hash = MessageDigest.getInstance("SHA-256").digest(key)
        val actual = "SHA256:" + Base64.getEncoder().withoutPadding().encodeToString(hash)
        if (expected == actual) return HostKeyRepository.OK
        if (expected != null) {
            changed = true
            return HostKeyRepository.CHANGED
        }
        unknown = UnknownHostKey(actual, HostKey(host, key).type)
        return HostKeyRepository.NOT_INCLUDED
    }

    override fun add(hostkey: HostKey?, userinfo: UserInfo?) = Unit
    override fun remove(host: String?, type: String?) = Unit
    override fun remove(host: String?, type: String?, key: ByteArray?) = Unit
    override fun getHostKey() = emptyArray<HostKey>()
    override fun getHostKey(host: String?, type: String?) = emptyArray<HostKey>()
    override fun getKnownHostsRepositoryID() = "HCR trusted host"
}

class SshConnection(
    private val endpoint: Endpoint,
    private val identity: PhoneKey,
    private val fingerprint: String?,
    private val onSnapshot: (Snapshot) -> Unit,
    private val onRequestError: (String) -> Unit,
    private val onFailure: (Exception) -> Unit
) : Closeable {
    private val writer = Executors.newSingleThreadExecutor()
    @Volatile private var session: Session? = null
    @Volatile private var closed = false
    private var output: OutputStream? = null
    private var sequence = 0

    fun start() {
        kotlin.concurrent.thread(name = "hcr-ssh") {
            try {
                readSession()
            } catch (e: Exception) {
                if (!closed) onFailure(e)
            } finally {
                session?.disconnect()
                writer.shutdownNow()
            }
        }
    }

    private fun readSession() {
        val hostKeys = PinnedHost(fingerprint)
        val client = JSch().apply {
            hostKeyRepository = hostKeys
            addIdentity(identity, null)
        }
        val connection = client.getSession(endpoint.user, endpoint.host, endpoint.port)
        session = connection
        if (closed) return
        connection.setConfig("StrictHostKeyChecking", "yes")
        connection.setConfig("PreferredAuthentications", "publickey")
        connection.setConfig("PubkeyAcceptedAlgorithms", "rsa-sha2-512,rsa-sha2-256")
        connection.serverAliveInterval = 15000
        connection.serverAliveCountMax = 3
        try {
            connection.connect(12000)
        } catch (e: JSchException) {
            hostKeys.unknown?.let { throw it }
            if (hostKeys.changed) throw IOException("Host key changed. Verify the laptop’s SSH keys before reconnecting.")
            if (e.message?.contains("Auth fail") == true) {
                throw IOException("SSH rejected this key. Check your username and add the public key to ~/.ssh/authorized_keys.")
            }
            throw e
        }
        if (closed) return
        val channel = connection.openChannel("exec") as ChannelExec
        channel.setPty(false)
        channel.setCommand("hcr connect")
        val errors = ByteArrayOutputStream()
        channel.setErrStream(errors)
        val input = channel.inputStream.bufferedReader(Charsets.UTF_8)
        output = channel.outputStream
        channel.connect(12000)
        if (closed) return
        subscribe("")
        input.useLines { lines ->
            for (line in lines) {
                try {
                    onSnapshot(Protocol.parse(line))
                } catch (e: RequestError) {
                    onRequestError(e.message ?: "Task request failed")
                }
            }
        }
        throw IOException(errors.toString("UTF-8").trim().take(500).ifEmpty { "HCR closed the connection." })
    }

    fun subscribe(directory: String) {
        if (closed || writer.isShutdown) return
        writer.execute {
            try {
                val out = checkNotNull(output)
                val request = Protocol.subscribe(++sequence, directory)
                out.write((request + "\n").toByteArray())
                out.flush()
            } catch (e: Exception) {
                if (!closed) onFailure(e)
            }
        }
    }

    override fun close() {
        closed = true
        writer.shutdownNow()
        kotlin.concurrent.thread(name = "hcr-close") { session?.disconnect() }
    }
}
