// SPDX-License-Identifier: Apache-2.0
// Copyright 2020,2022 Marcus Soll
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	  http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

function buildExportHtml() {
  var delta = quill.getContents();
  var converter = new window.QuillDeltaToHtmlConverter(delta.ops, {});
  var html = converter.convert();
  return '<!DOCTYPE HTML><html lang="' + document.documentElement.lang + '"><head><meta charset="UTF-8"><style>@font-face{font-family:"Oxygen";src:local("Oxygen Regular"),local("Oxygen-Regular")}html{font-family:"Oxygen",sans-serif;line-height:1.3;hyphens:auto;height:100%;}@media print{html{font-size:11px;-webkit-print-color-adjust:exact;color-adjust:exact;}}ul{list-style-type:disc;}a{color:#06c;}a:visited{color:#06c;}pre{color:whitesmoke;background-color:darkslategrey;padding:1em;}blockquote{border-left:0.5em solid grey;padding-left:1em;margin-left:1em;}img{max-width:100%;height:auto;}</style></head><body>' + html + '</body></html>'
}

var downloadLink = document.createElement('a');

document.getElementById("downloadHTML").addEventListener("click", function(){
  var html = buildExportHtml();
  downloadLink.href = window.URL.createObjectURL(new Blob([html], {type: ' text/html'}));
  downloadLink.download = location.pathname.split("/").slice(-1)[0] + ".html"
  document.body.appendChild(downloadLink);
  downloadLink.click();
  document.body.removeChild(downloadLink);
});

document.getElementById("downloadDelta").addEventListener("click", function(){
  var delta = quill.getContents();
  delta = JSON.stringify(delta);
  downloadLink.href = window.URL.createObjectURL(new Blob([delta], {type: ' text/plain'}));
  downloadLink.download = location.pathname.split("/").slice(-1)[0] + ".delta"
  document.body.appendChild(downloadLink);
  downloadLink.click();
  document.body.removeChild(downloadLink);
});

var printFrame = null;

document.getElementById("downloadPDF").addEventListener("click", function(){
  if(printFrame !== null) {
    document.body.removeChild(printFrame);
    printFrame = null;
  }
  printFrame = document.createElement('iframe');
  printFrame.style.cssText = 'position:absolute;left:-10000px;top:0;width:0;height:0;border:0;';
  printFrame.srcdoc = buildExportHtml();
  printFrame.addEventListener('load', function() {
    printFrame.contentWindow.addEventListener('afterprint', function() {
      if(printFrame !== null && printFrame.parentNode) {
        document.body.removeChild(printFrame);
      }
      printFrame = null;
    });
    try {
      printFrame.contentWindow.focus();
      printFrame.contentWindow.print();
    } catch (e) {
      console.log(e);
    }
  });
  document.body.appendChild(printFrame);
});
