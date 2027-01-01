# Fixes the output of crd-ref-docs. The line breaks of the comments are "<br />", and the ones of the templates "<br>".
s# *<br /># #g
s#: \\{\\}##g
s#\\([{}])#\1#g
s#<([a-z]+)>\. #\&lt;\1\&gt;. #g
s# +\|# |#g
