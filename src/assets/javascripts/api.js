"use strict";

(function() {
  var xfetch = function(resource, init) {
    init = init || {}
    if (['post', 'put', 'delete'].indexOf(init.method) !== -1) {
      init['headers'] = init['headers'] || {}
      init['headers']['x-requested-by'] = 'yarr'
    }
    return fetch(resource, init)
  }
  var api = function(method, endpoint, data) {
    var headers = {'Content-Type': 'application/json'}
    return xfetch(endpoint, {
      method: method,
      headers: headers,
      body: JSON.stringify(data),
    })
  }

  var json = function(res) { return res.json() }

  var param = function(query) {
    if (!query) return ''
    return '?' + Object.keys(query).map(function(key) {
      return encodeURIComponent(key) + '=' + encodeURIComponent(query[key])
    }).join('&')
  }

  var listBase = function(slug) {
    return './api/lists/' + encodeURIComponent(slug)
  }

  window.api = {
    lists: {
      list: function() {
        return api('get', './api/lists').then(json)
      },
      get: function(slug) {
        return api('get', listBase(slug)).then(json)
      },
      sync: function(slug) {
        return api('post', listBase(slug) + '/sync')
      },
      folders: function(slug) {
        return api('get', listBase(slug) + '/folders').then(json)
      },
      feeds: function(slug) {
        return api('get', listBase(slug) + '/feeds').then(json)
      },
      feed_errors: function(slug) {
        return api('get', listBase(slug) + '/feeds/errors').then(json)
      },
      stats: function(slug) {
        return api('get', listBase(slug) + '/stats').then(json)
      },
      items: function(slug, query) {
        return api('get', listBase(slug) + '/items' + param(query)).then(json)
      },
      mark_read: function(slug, query) {
        return api('put', listBase(slug) + '/items' + param(query))
      },
    },
    items: {
      get: function(id) {
        return api('get', './api/items/' + id).then(json)
      },
      update: function(id, data) {
        return api('put', './api/items/' + id, data)
      },
    },
    folders: {
      // Only the is_expanded UI state can be toggled — title and list
      // membership are owned by the git source.
      update: function(id, data) {
        return api('put', './api/folders/' + id, data)
      },
    },
    settings: {
      get: function() {
        return api('get', './api/settings').then(json)
      },
      update: function(data) {
        return api('put', './api/settings', data)
      },
    },
    status: function() {
      return api('get', './api/status').then(json)
    },
    logout: function() {
      return api('post', './logout')
    },
    crawl: function(url) {
      return api('get', './page?url=' + encodeURIComponent(url)).then(json)
    },
  }
})()
