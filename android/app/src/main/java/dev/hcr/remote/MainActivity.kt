package dev.hcr.remote

import android.app.Activity
import android.app.AlertDialog
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Intent
import android.graphics.Color
import android.graphics.Typeface
import android.graphics.drawable.GradientDrawable
import android.os.Build
import android.os.Bundle
import android.text.InputType
import android.view.Gravity
import android.view.View
import android.view.WindowInsets
import android.view.ViewGroup.LayoutParams.MATCH_PARENT
import android.view.ViewGroup.LayoutParams.WRAP_CONTENT
import android.view.inputmethod.InputMethodManager
import android.widget.Button
import android.widget.EditText
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import android.widget.Toast
import kotlin.concurrent.thread
import kotlin.math.roundToInt

class MainActivity : Activity() {
    private val saved by lazy { getSharedPreferences("hosts", MODE_PRIVATE) }
    private val ink = Color.rgb(235, 242, 247)
    private val quiet = Color.rgb(160, 176, 195)
    private val mint = Color.rgb(107, 230, 190)
    private val base = Color.rgb(12, 19, 30)
    private val panel = Color.rgb(23, 33, 48)
    private val border = Color.rgb(48, 63, 81)
    private val danger = Color.rgb(255, 158, 150)
    private var key: PhoneKey? = null
    private var connection: SshConnection? = null
    private var endpoint: Endpoint? = null
    private var resumeConnection = false
    private lateinit var screen: LinearLayout
    private lateinit var scroll: ScrollView
    private lateinit var host: EditText
    private lateinit var user: EditText
    private lateinit var port: EditText
    private lateinit var connectButton: Button
    private lateinit var message: TextView
    private lateinit var project: EditText
    private lateinit var tasks: LinearLayout
    private lateinit var scope: TextView
    private lateinit var machine: Button
    private lateinit var open: Button
    private var directory = ""
    private var showingDashboard = false
    private lateinit var keyPanel: LinearLayout

    override fun onCreate(state: Bundle?) {
        super.onCreate(state)
        scroll = ScrollView(this).apply {
            setBackgroundColor(base)
            isFillViewport = true
            setOnApplyWindowInsetsListener { v, insets ->
                if (Build.VERSION.SDK_INT >= 30) {
                    val padding = insets.getInsets(WindowInsets.Type.systemBars() or
                        WindowInsets.Type.displayCutout() or WindowInsets.Type.ime())
                    v.setPadding(padding.left, padding.top, padding.right, padding.bottom)
                }
                insets
            }
        }
        screen = column(22)
        scroll.addView(screen)
        setContentView(scroll)
        setup()
        thread(name = "hcr-keystore") {
            val result = runCatching { PhoneKey.load() }
            runOnUiThread {
                if (isDestroyed) return@runOnUiThread
                key = result.getOrNull()
                connectButton.isEnabled = key != null
                result.exceptionOrNull()?.let { message.text = getString(R.string.key_error, it.message.orEmpty()) }
                showKey()
            }
        }
    }

    private fun setup(error: String? = null) {
        showingDashboard = false
        rememberInputs()
        screen.removeAllViews()
        scroll.scrollTo(0, 0)
        val header = screen.line()
        header.addView(ImageView(this).apply { setImageResource(R.drawable.mark) }, dp(38), dp(38))
        header.label("  HCR Remote", 21, ink, true, weight = 1f)
        screen.label("Connect over SSH", 28, ink, true, top = 26)
        screen.label("Use the account that runs Herdr Core on your computer.", 15, quiet, top = 6)
        screen.caption("HOST")
        host = screen.field("laptop.local", saved.getString("host", ""))
        val fields = screen.line()
        val left = fields.addColumn(weight = 1f)
        val right = fields.addColumn(width = 96, gap = 12)
        left.caption("SSH USER")
        right.caption("PORT")
        user = left.field("username", saved.getString("user", ""))
        port = right.field("22", saved.getString("port", "22")).apply {
            inputType = InputType.TYPE_CLASS_NUMBER
        }
        connectButton = screen.button("Connect", true, top = 20) {
            if (connection == null) connect() else {
                disconnect()
                setup()
            }
        }
        connectButton.isEnabled = key != null
        message = screen.label(error.orEmpty(), 14, danger, top = 8)
        keyPanel = screen.card(14)
        showKey()
    }

    private fun showKey() {
        val card = keyPanel
        card.removeAllViews()
        card.label("This phone’s SSH key", 18, ink, true)
        card.label("Add this public key to ~/.ssh/authorized_keys on the host. For read-only access, prefix it with the restricted command shown below.", 14, quiet, top = 6)
        card.label("restrict,command=\"/absolute/path/to/hcr connect\"", 12, quiet, top = 8).typeface = Typeface.MONOSPACE
        val value = key?.authorizedKey
        if (value != null) {
            card.label(value, 12, mint, top = 14).apply {
                typeface = Typeface.MONOSPACE
                setTextIsSelectable(true)
            }
            val actions = card.line(12)
            actions.button("Copy key", weight = 1f) {
                getSystemService(ClipboardManager::class.java).setPrimaryClip(ClipData.newPlainText("HCR SSH public key", value))
                Toast.makeText(this, "Public key copied", Toast.LENGTH_SHORT).show()
            }
            actions.button("Share", weight = 1f, gap = 10) {
                val send = Intent(Intent.ACTION_SEND).setType("text/plain").putExtra(Intent.EXTRA_TEXT, value)
                startActivity(Intent.createChooser(send, "Share public key"))
            }
        } else if (message.text.isEmpty()) {
            card.label("Preparing key in Android Keystore…", 14, mint, top = 12)
        }
    }

    private fun rememberInputs() {
        if (!::host.isInitialized) return
        saved.edit().putString("host", host.text.toString().trim())
            .putString("user", user.text.toString().trim()).putString("port", port.text.toString()).apply()
    }

    private fun connect() {
        val identity = key ?: return
        rememberInputs()
        val address = host.text.toString().trim().lowercase()
        val username = user.text.toString().trim()
        val number = port.text.toString().toIntOrNull() ?: 0
        if (address.isEmpty() || address.any { it.isWhitespace() || it in "/@" } || username.isBlank() || number !in 1..65535) {
            message.setText(R.string.invalid_host)
            return
        }
        hideKeyboard()
        val target = Endpoint(address, number, username)
        endpoint = target
        val pin = "key:${target.server}"
        message.text = ""
        connectButton.setText(R.string.cancel_connect)
        listOf(host, port, user).forEach { it.isEnabled = false }
        lateinit var ssh: SshConnection
        ssh = SshConnection(target, identity, saved.getString(pin, null),
            onSnapshot = { snapshot ->
                runOnUiThread {
                    if (connection === ssh) {
                        if (!showingDashboard) dashboard(target)
                        showTasks(snapshot)
                    }
                }
            },
            onRequestError = { error ->
                runOnUiThread {
                    if (connection === ssh) {
                        if (!showingDashboard) {
                            disconnect()
                            setup(error)
                        } else {
                            message.text = error
                            open.isEnabled = true
                            machine.isEnabled = true
                        }
                    }
                }
            },
            onFailure = { error ->
                runOnUiThread {
                    if (connection === ssh) {
                        disconnect()
                        if (error is UnknownHostKey) {
                            setup()
                            AlertDialog.Builder(this)
                                .setTitle("Trust ${target.server}?")
                                .setMessage("Verify this ${error.algorithm} fingerprint on your computer before continuing.\n\n${error.fingerprint}")
                                .setNegativeButton("Cancel", null)
                                .setPositiveButton("Trust and connect") { _, _ ->
                                    saved.edit().putString(pin, error.fingerprint).apply()
                                    connect()
                                }.show()
                        } else {
                            setup(error.message ?: "Connection failed")
                        }
                    }
                }
            })
        connection = ssh
        ssh.start()
    }

    private fun dashboard(target: Endpoint) {
        showingDashboard = true
        screen.removeAllViews()
        scroll.scrollTo(0, 0)
        val top = screen.line()
        top.label("●  Connected", 14, mint, true, weight = 1f)
        top.button("Disconnect") { disconnect(); setup() }
        screen.label(target.host, 28, ink, true, top = 16)
        screen.label("${target.user}  ·  SSH ${target.port}", 14, quiet, top = 3)
        val filters = screen.card(22)
        filters.label("Project directory", 16, ink, true)
        filters.label("Relative to your SSH home folder", 13, quiet, top = 3)
        project = filters.field("projects/frontend", saved.getString(pathKey(target), ""), top = 12)
        val row = filters.line(10)
        machine = row.button("Machine", weight = 1f) { switchTo("") }
        open = row.button("Open project", true, weight = 1.3f, gap = 10) {
            val path = project.text.toString().trim()
            if (path.isEmpty()) message.setText(R.string.invalid_directory) else switchTo(path)
        }
        message = screen.label("", 14, danger, top = 6)
        scope = screen.label("", 20, ink, true, top = 14)
        tasks = screen.addColumn()
    }

    private fun pathKey(target: Endpoint) = "path:${target.user}@${target.server}"

    private fun switchTo(path: String) {
        hideKeyboard()
        message.text = ""
        open.isEnabled = false
        machine.isEnabled = false
        connection?.subscribe(path)
    }

    private fun showTasks(snapshot: Snapshot) {
        if (directory != snapshot.directory) scroll.scrollTo(0, 0)
        directory = snapshot.directory
        if (directory.isNotEmpty()) endpoint?.let { saved.edit().putString(pathKey(it), directory).apply() }
        open.isEnabled = true
        machine.isEnabled = true
        val active = snapshot.tasks.count { it.active }
        scope.text = if (directory.isEmpty()) "Active tasks  ·  $active" else "~/$directory  ·  $active active"
        tasks.removeAllViews()
        if (snapshot.tasks.isEmpty()) {
            val text = if (directory.isEmpty()) "No active HCR tasks on this machine." else "No public tasks in this project."
            tasks.card(16).label(text, 15, quiet)
        }
        for ((root, group) in snapshot.tasks.groupBy { it.project }) {
            tasks.label(root, 13, quiet, top = 18).typeface = Typeface.MONOSPACE
            val list = tasks.card(8)
            for ((index, task) in group.withIndex()) {
                if (index > 0) list.addView(View(this).apply { setBackgroundColor(border) },
                    LinearLayout.LayoutParams(MATCH_PARENT, dp(1)).apply { setMargins(0, dp(14), 0, dp(14)) })
                val row = list.line()
                row.label(task.name, 16, ink, true, weight = 1f)
                val color = when {
                    task.status in listOf("Failed", "Timed out") -> danger
                    task.active -> mint
                    else -> quiet
                }
                row.label("  " + task.status, 13, color, true)
                val info = listOf(task.address, task.detail, task.description).filter { it.isNotBlank() }
                if (info.isNotEmpty()) list.label(info.joinToString("  ·  "), 13, quiet, top = 4)
            }
        }
    }

    private fun disconnect() {
        val ssh = connection
        connection = null
        ssh?.close()
    }

    override fun onStop() {
        rememberInputs()
        resumeConnection = connection != null
        disconnect()
        super.onStop()
    }

    override fun onStart() {
        super.onStart()
        if (resumeConnection) {
            resumeConnection = false
            setup()
            connect()
        }
    }

    private fun hideKeyboard() {
        getSystemService(InputMethodManager::class.java).hideSoftInputFromWindow(screen.windowToken, 0)
    }

    private fun dp(value: Int) = (value * resources.displayMetrics.density).roundToInt()

    private fun shape(color: Int, radius: Int, stroke: Boolean = false) = GradientDrawable().apply {
        setColor(color)
        cornerRadius = dp(radius).toFloat()
        if (stroke) setStroke(dp(1), border)
    }

    private fun column(padding: Int = 0) = LinearLayout(this).apply {
        orientation = LinearLayout.VERTICAL
        setPadding(dp(padding), dp(padding), dp(padding), dp(padding))
    }

    private fun LinearLayout.place(child: View, weight: Float = 0f, top: Int = 0, gap: Int = 0, width: Int = 0) {
        val size = when {
            weight > 0 -> 0
            width > 0 -> dp(width)
            orientation == LinearLayout.VERTICAL -> MATCH_PARENT
            else -> WRAP_CONTENT
        }
        addView(child, LinearLayout.LayoutParams(size, WRAP_CONTENT, weight).apply {
            topMargin = dp(top)
            marginStart = dp(gap)
        })
    }

    private fun LinearLayout.addColumn(weight: Float = 0f, width: Int = 0, gap: Int = 0) =
        column().also { place(it, weight, gap = gap, width = width) }

    private fun LinearLayout.card(top: Int) = column(16).also {
        it.background = shape(panel, 18)
        place(it, top = top)
    }

    private fun LinearLayout.line(top: Int = 0) = LinearLayout(this@MainActivity).also {
        it.gravity = Gravity.CENTER_VERTICAL
        place(it, top = top)
    }

    private fun LinearLayout.caption(text: String) =
        label(text, 12, quiet, true, top = 18).apply { letterSpacing = 0.1f }

    private fun LinearLayout.label(value: String, size: Int, color: Int, bold: Boolean = false,
                                   top: Int = 0, weight: Float = 0f) = TextView(this@MainActivity).also {
        it.text = value
        it.textSize = size.toFloat()
        it.setTextColor(color)
        if (bold) it.typeface = Typeface.DEFAULT_BOLD
        place(it, weight, top)
    }

    private fun LinearLayout.field(hint: String, value: String?, top: Int = 7) = EditText(this@MainActivity).also {
        it.hint = hint
        it.setText(value)
        it.setSingleLine()
        it.inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS
        it.setHintTextColor(quiet)
        it.setTextColor(ink)
        it.textSize = 16f
        it.background = shape(base, 12, true)
        it.setPadding(dp(14), dp(14), dp(14), dp(14))
        place(it, top = top)
    }

    private fun LinearLayout.button(title: String, primary: Boolean = false, weight: Float = 0f,
                                    top: Int = 0, gap: Int = 0, action: () -> Unit) = Button(this@MainActivity).also {
        it.text = title
        it.isAllCaps = false
        it.textSize = 15f
        it.typeface = Typeface.DEFAULT_BOLD
        it.setTextColor(if (primary) base else ink)
        it.background = shape(if (primary) mint else border, 12)
        it.minHeight = dp(48)
        it.setPadding(dp(10), dp(10), dp(10), dp(10))
        it.setOnClickListener { action() }
        place(it, weight, top, gap)
    }
}
