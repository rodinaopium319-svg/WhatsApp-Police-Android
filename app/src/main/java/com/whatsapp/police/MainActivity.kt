package com.whatsapp.police

import android.app.Activity
import android.app.AlertDialog
import android.content.Intent
import android.content.SharedPreferences
import android.graphics.Typeface
import android.net.Uri
import android.os.Bundle
import android.text.InputType
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.view.inputmethod.EditorInfo
import android.widget.BaseAdapter
import android.widget.Button
import android.widget.EditText
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.ListView
import android.widget.TextView
import android.widget.Toast
import android.widget.ViewFlipper
import org.json.JSONArray
import org.json.JSONObject
import java.io.File

class MainActivity : Activity() {

    companion object {
        var bridge: wabridge.Bridge? = null
        var starting = false
        var eventSink: ((String) -> Unit)? = null
    }

    private lateinit var prefs: SharedPreferences
    private var fontRegular: Typeface? = null

    private lateinit var flipper: ViewFlipper
    private lateinit var bgView: ImageView

    // pair page
    private lateinit var pairHint: TextView
    private lateinit var pairInput: EditText
    private lateinit var codeText: TextView
    private lateinit var stepsText: TextView

    // list page
    private lateinit var profileBtn: TextView
    private val chats = mutableListOf<ChatItem>()
    private lateinit var chatAdapter: BaseAdapter
    private var meText = ""

    // chat page
    private lateinit var chatTitle: TextView
    private val messages = mutableListOf<MsgItem>()
    private lateinit var msgAdapter: BaseAdapter
    private var currentChat = ""
    private var currentIsGroup = false

    // reply / pin reply
    private lateinit var replyBar: LinearLayout
    private lateinit var replyPreview: TextView
    private var replyId = ""
    private var replySender = ""
    private var replyText = ""
    private var replyPinned = false

    data class ChatItem(
        val jid: String, val name: String, val isGroup: Boolean,
        val lastText: String, val lastTs: Long, val unread: Int
    )

    data class MsgItem(
        val id: String, val sender: String, val senderName: String,
        val text: String, val ts: Long, val fromMe: Boolean,
        val quotedText: String = "", val quotedSender: String = ""
    )

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        prefs = getSharedPreferences("whatsapp-police", MODE_PRIVATE)
        try { fontRegular = Typeface.createFromAsset(assets, "fonts/Inter.ttf") } catch (_: Exception) {}

        setContentView(R.layout.activity_main)
        flipper = findViewById(R.id.flipper)
        bgView = findViewById(R.id.bgView)
        pairHint = findViewById(R.id.pairHint)
        pairInput = findViewById(R.id.pairInput)
        codeText = findViewById(R.id.codeText)
        stepsText = findViewById(R.id.stepsText)
        profileBtn = findViewById(R.id.profileBtn)
        chatTitle = findViewById(R.id.chatTitle)
        replyBar = findViewById(R.id.replyBar)
        replyPreview = findViewById(R.id.replyPreview)
        findViewById<TextView>(R.id.replyClose).setOnClickListener { clearReply() }

        applyFont(findViewById(android.R.id.content))
        applyBackground(prefs.getString("bg", null))
        eventSink = { json -> runOnUiThread { onBridgeEvent(json) } }
        if (android.os.Build.VERSION.SDK_INT >= 33 &&
            checkSelfPermission(android.Manifest.permission.POST_NOTIFICATIONS) != android.content.pm.PackageManager.PERMISSION_GRANTED) {
            requestPermissions(arrayOf(android.Manifest.permission.POST_NOTIFICATIONS), 7)
        }

        chatAdapter = object : BaseAdapter() {
            override fun getCount() = chats.size
            override fun getItem(i: Int) = chats[i]
            override fun getItemId(i: Int) = i.toLong()
            override fun getView(i: Int, v: View?, parent: ViewGroup): View {
                val row = v ?: layoutInflater.inflate(R.layout.item_chat, parent, false)
                val c = chats[i]
                row.findViewById<TextView>(R.id.chatName).text =
                    if (c.unread > 0) "${c.name} (${c.unread})" else c.name
                row.findViewById<TextView>(R.id.chatPreview).text = c.lastText
                applyFont(row)
                return row
            }
        }
        findViewById<ListView>(R.id.chatList).adapter = chatAdapter
        findViewById<ListView>(R.id.chatList).setOnItemClickListener { _, _, i, _ -> openChat(chats[i]) }

        msgAdapter = object : BaseAdapter() {
            override fun getCount() = messages.size
            override fun getItem(i: Int) = messages[i]
            override fun getItemId(i: Int) = i.toLong()
            override fun getView(i: Int, v: View?, parent: ViewGroup): View {
                val row = v ?: layoutInflater.inflate(R.layout.item_message, parent, false)
                val m = messages[i]
                val bubble = row.findViewById<LinearLayout>(R.id.bubble)
                row.findViewById<TextView>(R.id.msgText).text = m.text
                val quoteTv = row.findViewById<TextView>(R.id.quoteText)
                if (m.quotedText.isNotEmpty()) {
                    quoteTv.text = "\u21A9 " + m.quotedText
                    quoteTv.visibility = View.VISIBLE
                } else {
                    quoteTv.visibility = View.GONE
                }
                val nameTv = row.findViewById<TextView>(R.id.senderName)
                val label = if (!m.fromMe && currentIsGroup)
                    m.senderName.ifEmpty { "+" + m.sender.substringBefore("@").substringBefore(":") }
                else ""
                if (label.isNotEmpty()) {
                    nameTv.text = label
                    nameTv.visibility = View.VISIBLE
                } else {
                    nameTv.visibility = View.GONE
                }
                if (m.fromMe) {
                    bubble.setBackgroundResource(R.drawable.bubble_out)
                    (row as LinearLayout).gravity = Gravity.END
                } else {
                    bubble.setBackgroundResource(R.drawable.bubble_in)
                    (row as LinearLayout).gravity = Gravity.START
                }
                applyFont(row)
                return row
            }
        }
        findViewById<ListView>(R.id.msgList).adapter = msgAdapter
        findViewById<ListView>(R.id.msgList).setOnItemLongClickListener { _, _, i, _ ->
            showMessageMenu(messages[i]); true
        }

        findViewById<TextView>(R.id.backBtn).setOnClickListener { showListPage() }
        findViewById<TextView>(R.id.bgBtnList).setOnClickListener { pickBackground() }
        findViewById<TextView>(R.id.bgBtnChat).setOnClickListener { pickBackground() }
        findViewById<TextView>(R.id.logoutBtn).setOnClickListener { confirmLogout() }
        profileBtn.setOnClickListener {
            AlertDialog.Builder(this, android.R.style.Theme_Material_Dialog)
                .setTitle("My profile")
                .setMessage(if (meText.isEmpty()) "Loading..." else meText)
                .setPositiveButton("OK", null)
                .show()
        }

        findViewById<Button>(R.id.pairGo).setOnClickListener { requestPairingCode() }
        pairInput.setOnEditorActionListener { _, _, _ -> requestPairingCode(); true }

        findViewById<TextView>(R.id.sendBtn).setOnClickListener { submitMessage() }
        findViewById<EditText>(R.id.msgInput).setOnEditorActionListener { _, actionId, _ ->
            if (actionId == EditorInfo.IME_ACTION_SEND) { submitMessage(); true } else false
        }

        startBridge()
    }

    // ---------- bridge ----------

    private fun startBridge() {
        val existing = bridge
        if (existing != null) {
            if (existing.isLinked()) showListPage()
            else showPairPage("Enter your phone number with country code, then tap Get pairing code")
            return
        }
        showPairPage("Starting...")
        startKeepAlive()
    }

    private fun startKeepAlive() {
        val i = Intent(this, KeepAliveService::class.java)
        if (android.os.Build.VERSION.SDK_INT >= 26) startForegroundService(i) else startService(i)
    }

    private fun onBridgeEvent(json: String) {
        val o = try { JSONObject(json) } catch (_: Exception) { return }
        when (o.optString("type")) {
            "state" -> when (o.optString("state")) {
                "awaiting_phone" ->
                    showPairPage("Enter your phone number with country code, then tap Get pairing code")
                "connected" -> {
                    val me = o.optString("me")
                    val meName = o.optString("meName")
                    meText = listOf(meName, "+" + me.substringBefore("@").substringBefore(":"))
                        .filter { it.isNotEmpty() && it != "+" }.joinToString("\n")
                    if (meName.isNotEmpty()) profileBtn.text = meName
                    showListPage()
                }
                "disconnected" ->
                    Toast.makeText(this, "Disconnected, reconnecting...", Toast.LENGTH_SHORT).show()
                "logged_out" -> {
                    chats.clear(); chatAdapter.notifyDataSetChanged()
                    messages.clear(); msgAdapter.notifyDataSetChanged()
                    currentChat = ""
                    meText = ""
                    profileBtn.text = "WhatsApp Police"
                    try { bridge?.stop() } catch (_: Exception) {}
                    bridge = null
                    try { stopService(Intent(this, KeepAliveService::class.java)) } catch (_: Exception) {}
                    showPairPage("Logged out. Close and reopen the app to link again.")
                }
            }
            "pairing" -> {
                codeText.text = o.optString("code")
                codeText.visibility = View.VISIBLE
                stepsText.visibility = View.VISIBLE
                pairHint.text = "Code ready"
            }
            "pair_error" ->
                pairHint.text = o.optString("error").ifEmpty { "Pairing failed, try again" }
            "chats" -> loadChats()
            "message" -> {
                if (o.optString("chat") == currentChat && currentChat.isNotEmpty()) {
                    loadMessages(currentChat)
                }
                loadChats()
            }
        }
    }

    // ---------- pairing ----------

    private fun showPairPage(hint: String) {
        flipper.displayedChild = 0
        pairHint.text = hint
    }

    private fun requestPairingCode() {
        val phone = pairInput.text.toString().filter { it.isDigit() }
        if (phone.length < 8) {
            pairHint.text = "Enter the full number with country code"
            return
        }
        val b = bridge ?: return
        pairHint.text = "Requesting code..."
        codeText.visibility = View.GONE
        stepsText.visibility = View.GONE
        Thread {
            try {
                val code = b.requestPairingCode(phone)
                runOnUiThread {
                    codeText.text = code
                    codeText.visibility = View.VISIBLE
                    stepsText.visibility = View.VISIBLE
                    pairHint.text = "Code ready"
                }
            } catch (e: Exception) {
                runOnUiThread { pairHint.text = e.message ?: "Failed, try again" }
            }
        }.start()
    }

    // ---------- chat list ----------

    private fun showListPage() {
        flipper.displayedChild = 1
        currentChat = ""
        clearReply()
        loadChats()
    }

    private fun loadChats() {
        val b = bridge ?: return
        val arr = try { JSONArray(b.getChatsJSON()) } catch (_: Exception) { return }
        val list = mutableListOf<ChatItem>()
        for (i in 0 until arr.length()) {
            val c = arr.getJSONObject(i)
            list.add(ChatItem(
                c.optString("jid"), c.optString("name"), c.optBoolean("isGroup"),
                c.optString("lastText"), c.optLong("lastTs"), c.optInt("unread")
            ))
        }
        chats.clear()
        chats.addAll(list)
        chatAdapter.notifyDataSetChanged()
    }

    // ---------- chat view ----------

    private fun openChat(c: ChatItem) {
        currentChat = c.jid
        currentIsGroup = c.isGroup
        clearReply()
        chatTitle.text = c.name
        flipper.displayedChild = 2
        loadMessages(c.jid)
    }

    private fun loadMessages(jid: String) {
        val b = bridge ?: return
        val arr = try { JSONArray(b.getMessagesJSON(jid, 200)) } catch (_: Exception) { return }
        val list = mutableListOf<MsgItem>()
        for (i in 0 until arr.length()) {
            val m = arr.getJSONObject(i)
            list.add(MsgItem(
                m.optString("id"), m.optString("sender"), m.optString("senderName"),
                m.optString("text"), m.optLong("ts"), m.optBoolean("fromMe"),
                m.optString("quotedText"), m.optString("quotedSender")
            ))
        }
        messages.clear()
        messages.addAll(list)
        msgAdapter.notifyDataSetChanged()
    }

    private fun submitMessage() {
        val input = findViewById<EditText>(R.id.msgInput)
        val v = input.text.toString().trim()
        if (v.isEmpty() || currentChat.isEmpty()) return
        val b = bridge ?: return
        input.setText("")
        val qId = replyId
        val qSender = replySender
        val qText = replyText
        Thread {
            try {
                if (qId.isNotEmpty()) b.sendReply(currentChat, v, qId, qSender, qText)
                else b.sendMessage(currentChat, v)
            } catch (e: Exception) {
                runOnUiThread {
                    Toast.makeText(this, "Send failed: ${e.message}", Toast.LENGTH_LONG).show()
                }
            }
        }.start()
        if (!replyPinned) clearReply()
    }

    // ---------- reply / pin reply ----------

    private fun showMessageMenu(m: MsgItem) {
        val items = arrayOf("Reply", if (replyPinned && replyId == m.id) "Unpin reply" else "Pin reply")
        AlertDialog.Builder(this, android.R.style.Theme_Material_Dialog)
            .setItems(items) { _, which ->
                if (which == 0) setReply(m, false) else setReply(m, true)
            }
            .show()
    }

    private fun setReply(m: MsgItem, pin: Boolean) {
        replyId = m.id
        replySender = m.sender
        replyText = m.text
        replyPinned = pin
        val who = if (m.fromMe) "you" else m.senderName.ifEmpty { "+" + m.sender.substringBefore("@").substringBefore(":") }
        replyPreview.text = (if (pin) "Pinned reply to " else "Replying to ") + who + ": " + m.text
        replyBar.visibility = View.VISIBLE
        findViewById<EditText>(R.id.msgInput).requestFocus()
    }

    private fun clearReply() {
        replyId = ""
        replySender = ""
        replyText = ""
        replyPinned = false
        replyBar.visibility = View.GONE
    }

    // ---------- logout ----------

    private fun confirmLogout() {
        AlertDialog.Builder(this, android.R.style.Theme_Material_Dialog)
            .setTitle("Log out")
            .setMessage("Unlink this device from WhatsApp?")
            .setNegativeButton("Cancel", null)
            .setPositiveButton("Log out") { _, _ ->
                Thread { try { bridge?.logout() } catch (_: Exception) {} }.start()
            }
            .show()
    }

    // ---------- background ----------

    private fun pickBackground() {
        val i = Intent(Intent.ACTION_OPEN_DOCUMENT).apply {
            addCategory(Intent.CATEGORY_OPENABLE)
            type = "image/*"
            addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_GRANT_PERSISTABLE_URI_PERMISSION)
        }
        startActivityForResult(i, 42)
    }

    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        super.onActivityResult(requestCode, resultCode, data)
        if (requestCode == 42 && resultCode == RESULT_OK && data?.data != null) {
            val uri = data.data!!
            try { contentResolver.takePersistableUriPermission(uri, Intent.FLAG_GRANT_READ_URI_PERMISSION) } catch (_: Exception) {}
            prefs.edit().putString("bg", uri.toString()).apply()
            applyBackground(uri.toString())
        }
    }

    private fun applyBackground(uriStr: String?) {
        if (uriStr.isNullOrEmpty()) { bgView.setImageDrawable(null); return }
        try { bgView.setImageURI(Uri.parse(uriStr)) } catch (_: Exception) {}
    }

    // ---------- misc ----------

    private fun applyFont(v: View) {
        if (v is TextView && fontRegular != null) v.typeface = fontRegular
        if (v is ViewGroup) for (i in 0 until v.childCount) applyFont(v.getChildAt(i))
    }

    @Deprecated("Deprecated in Java")
    override fun onBackPressed() {
        if (flipper.displayedChild == 2) showListPage()
        else super.onBackPressed()
    }

    override fun onDestroy() {
        super.onDestroy()
        // the keep-alive service owns the connection now, so leave it running
        eventSink = null
    }
}
