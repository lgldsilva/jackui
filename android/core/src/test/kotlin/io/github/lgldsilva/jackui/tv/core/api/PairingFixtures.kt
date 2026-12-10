package io.github.lgldsilva.jackui.tv.core.api

/** Bodies shaped exactly like internal/handlers/auth_device.go responses. */
object PairingFixtures {
    const val START =
        """{"deviceCode":"dc-123","userCode":"ABCD-EFGH","verificationPath":"/link?code=ABCD-EFGH","expiresIn":600,"interval":5}"""

    const val APPROVED =
        """{"deviceKey":"jkd_secret","deviceKeyId":7,"deviceId":"tv-1","access":"acc.jwt",""" +
            """"expiresAt":"2026-09-21T13:33:20Z","mediaToken":"media.jwt","mediaExpiresAt":"2026-09-21T13:46:40Z",""" +
            """"user":{"id":3,"username":"alice","email":"a@x","role":"user","status":"active"}}"""

    const val SESSION =
        """{"deviceKeyId":7,"deviceId":"tv-1","access":"acc2.jwt","expiresAt":"2026-09-21T13:33:20.123456789+00:00",""" +
            """"mediaToken":"media2.jwt","mediaExpiresAt":"2026-09-21T13:46:40Z"}"""
}
