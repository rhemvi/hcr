package dev.hcr.remote

import org.json.JSONObject

data class Task(
    val project: String, val name: String, val status: String, val active: Boolean,
    val address: String, val description: String, val detail: String
)

data class Snapshot(val directory: String, val tasks: List<Task>)

object Protocol {
    fun subscribe(id: Int, directory: String): String = JSONObject()
        .put("jsonrpc", "2.0")
        .put("id", id)
        .put("method", "task.subscribe")
        .put("params", JSONObject().put("directory", directory))
        .toString()

    fun parse(line: String): Snapshot {
        val message = JSONObject(line)
        require(message.getString("jsonrpc") == "2.0")
        message.optJSONObject("error")?.let { throw RequestError(it.getString("message")) }
        val result = if (message.has("id")) message.getJSONObject("result") else {
            require(message.getString("method") == "task.updated")
            message.getJSONObject("params")
        }
        val rows = result.getJSONArray("tasks")
        return Snapshot(result.getString("directory"), List(rows.length()) { index ->
            val item = rows.getJSONObject(index)
            Task(item.getString("project"), item.getString("name"), item.getString("status"),
                item.getBoolean("active"), item.optString("address"), item.optString("description"),
                item.optString("detail"))
        })
    }
}

class RequestError(message: String) : Exception(message)
