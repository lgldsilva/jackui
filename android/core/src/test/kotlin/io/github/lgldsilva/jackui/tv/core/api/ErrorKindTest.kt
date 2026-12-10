package io.github.lgldsilva.jackui.tv.core.api

import java.io.IOException
import java.net.UnknownHostException
import javax.net.ssl.SSLHandshakeException
import kotlin.test.Test
import kotlin.test.assertEquals

class ErrorKindTest {
    @Test
    fun `every failure maps to a kind`() {
        assertEquals(ErrorKind.UNKNOWN_HOST, errorKind(ApiException.Network(UnknownHostException("h"))))
        assertEquals(ErrorKind.NETWORK, errorKind(ApiException.Network(IOException("x"))))
        assertEquals(ErrorKind.TLS, errorKind(ApiException.Tls(SSLHandshakeException("x"))))
        assertEquals(ErrorKind.TIMEOUT, errorKind(ApiException.Timeout(IOException("x"))))
        assertEquals(ErrorKind.REDIRECT, errorKind(ApiException.Redirect(301)))
        assertEquals(ErrorKind.RATE_LIMITED, errorKind(ApiException.Http(429, null, null)))
        assertEquals(ErrorKind.NOT_FOUND, errorKind(ApiException.Http(404, null, null)))
        assertEquals(ErrorKind.SERVER, errorKind(ApiException.Http(500, null, null)))
        assertEquals(ErrorKind.PROTOCOL, errorKind(ApiException.Protocol("x")))
        assertEquals(ErrorKind.UNAUTHORIZED, errorKind(ApiException.Http(401, null, null)))
        assertEquals(ErrorKind.UNAUTHORIZED, errorKind(ApiException.Http(403, null, null)))
        assertEquals(ErrorKind.UNAUTHORIZED, errorKind(ApiException.Unauthorized()))
        assertEquals(ErrorKind.LOCAL, errorKind(IllegalStateException("disk")))
    }
}
